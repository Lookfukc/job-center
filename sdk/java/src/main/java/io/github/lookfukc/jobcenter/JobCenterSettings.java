package io.github.lookfukc.jobcenter;

import java.net.InetAddress;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.UnknownHostException;
import java.math.BigDecimal;
import java.time.DateTimeException;
import java.time.Duration;
import java.time.ZoneId;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

import org.springframework.core.env.Environment;

/**
 * 执行器的配置：前缀 {@code job-center}，从 Spring 的 {@link Environment} 读取，因此
 * {@code JOB_CENTER_SERVER}、{@code JOB_CENTER_SHUTDOWN_TIMEOUT} 等环境变量同样生效（Spring 的宽松匹配）。
 *
 * <p>配置项：
 * <table border="1">
 * <caption>配置项、默认值与说明</caption>
 * <tr><th>配置</th><th>默认</th><th>说明</th></tr>
 * <tr><td>job-center.enabled</td><td>true</td><td>为 false 时不创建任何 bean</td></tr>
 * <tr><td>job-center.server</td><td>无</td><td>调度中心地址，未配置时不启动执行器，只输出一行 WARN 日志</td></tr>
 * <tr><td>job-center.app</td><td>spring.application.name</td><td>配置了 server 时必填</td></tr>
 * <tr><td>job-center.token</td><td>无</td><td>执行器令牌，至少 16 个字符，配置了 server 时必填</td></tr>
 * <tr><td>job-center.port</td><td>9700</td><td>执行器自身的监听端口，0 表示自动选择</td></tr>
 * <tr><td>job-center.bind</td><td>空</td><td>只监听指定网卡（IP），空表示监听所有网卡</td></tr>
 * <tr><td>job-center.advertise</td><td>自动推断</td><td>上报给中心的 host:port</td></tr>
 * <tr><td>job-center.instance-name</td><td>主机名</td><td>仅用于显示</td></tr>
 * <tr><td>job-center.version</td><td>空</td><td>仅用于显示</td></tr>
 * <tr><td>job-center.shutdown-timeout</td><td>10s</td><td>关闭时等待任务结束的时间，写法如 {@code 500ms}、{@code 10s}、
 *     {@code 1m30s}、{@code 2h}，只写数字按秒计</td></tr>
 * <tr><td>job-center.auto-create</td><td>false</td><td>应用在中心的设置，随心跳上报：执行器已上报但中心尚未注册的任务是否自动注册</td></tr>
 * <tr><td>job-center.timezone</td><td>空</td><td>应用的任务按哪个时区计算定时表达式（如 {@code Asia/Shanghai}），空表示 UTC</td></tr>
 * <tr><td>job-center.retention-days</td><td>30</td><td>应用的执行记录和日志在中心的保留天数，1–3650；{@code -1} 表示永久保留</td></tr>
 * <tr><td>job-center.log-level</td><td>info</td><td>任务日志上报中心的最低级别：debug、info、warn、error，
 *     低于该级别的不记录、不上报；只在本程序内过滤，不随心跳上报</td></tr>
 * <tr><td>job-center.max-report-bytes</td><td>4194304</td><td>单次向中心推送日志、上报结果时请求体的上限（字节），日志特别多时按这个大小分批推送；
 *     纯数字按字节，也可带单位写 {@code 512KB}、{@code 1.5MB}（不区分大小写）；范围 65536–16777216（64KB–16MB），
 *     16 MB 是中心的上限；留空或写 0 使用默认值；只在本程序内生效，不随心跳上报</td></tr>
 * </table>
 *
 * <p>配置了 server 时，其余配置有误（令牌过短、端口越界等）立即抛出异常，应用启动失败——携带错误配置静默启动，
 * 后果比启动失败更严重。
 * 本类不可变，可在多个线程中使用。
 */
public final class JobCenterSettings {
    /** 配置前缀 */
    public static final String PREFIX = "job-center";
    /** 执行器默认监听端口 */
    public static final int DEFAULT_PORT = 9700;
    /** 关闭时默认等待任务结束的时间 */
    public static final Duration DEFAULT_SHUTDOWN_TIMEOUT = Duration.ofSeconds(10);
    /** 执行器令牌的最短长度 */
    public static final int MIN_TOKEN_LENGTH = 16;
    /** 执行记录默认保留的天数 */
    public static final int DEFAULT_RETENTION_DAYS = 30;
    /** 单次推送日志、上报结果的请求体默认上限（4 MB） */
    public static final int DEFAULT_MAX_REPORT_BYTES = 4 << 20;
    /** 请求体上限的最小值（64 KB） */
    public static final int MIN_REPORT_BYTES = 64 << 10;
    /** 请求体上限的最大值（16 MB），中心一侧的限制，超了中心会拒收。 */
    public static final int MAX_REPORT_BYTES = 16 << 20;
    /** 日志级别顺序：debug 最低，error 最高。 */
    static final String[] LEVELS = { "debug", "info", "warn", "error" };

    private static final Pattern RUN_ID = Pattern.compile("[A-Za-z0-9_-]{1,64}");
    // 每段为「数字 + 可选单位」。数字与单位之间不留空白（"1 s 2" 不视为合法写法），段与段之间允许空格。
    private static final Pattern DURATION_PART = Pattern.compile("\\s*(\\d+(?:\\.\\d+)?)(ms|s|m|h)?");
    // 字节数：纯数字按字节，可带单位 KB、MB（不区分大小写），数字与单位之间允许空白。
    private static final Pattern BYTE_SIZE = Pattern.compile("(?i)(\\d+(?:\\.\\d+)?)\\s*(KB|MB)?");

    private final boolean enabled;
    private final String server;
    private final String app;
    private final String token;
    private final String bind;
    private final int port;
    private final String advertise;
    private final String instanceName;
    private final String version;
    private final Duration shutdownTimeout;
    private final boolean autoCreate;
    private final String timezone;
    /** 0 表示使用默认值，-1 表示永久保留，其余为 1–3650。 */
    private final int retentionDays;
    /** 空串表示 info。 */
    private final String logLevel;
    /** 0 表示未设置，使用默认值 {@link #DEFAULT_MAX_REPORT_BYTES}；取值见 {@link #maxReportBytes()}。 */
    private final int maxReportBytes;

    private JobCenterSettings(Builder b) {
        this.enabled = b.enabled;
        this.server = b.server;
        this.app = b.app;
        this.token = b.token;
        this.bind = b.bind;
        this.port = b.port;
        this.advertise = b.advertise;
        this.instanceName = b.instanceName;
        this.version = b.version;
        this.shutdownTimeout = b.shutdownTimeout;
        this.autoCreate = b.autoCreate;
        this.timezone = b.timezone;
        this.retentionDays = b.retentionDays;
        this.logLevel = b.logLevel;
        this.maxReportBytes = b.maxReportBytes;
    }

    /** 从 Spring 的 Environment 读取配置。只读取不校验，校验见 {@link #validate()}。 */
    public static JobCenterSettings from(Environment env) {
        Builder b = builder();
        b.enabled = !isDisabled(env.getProperty(PREFIX + ".enabled"));
        b.server = trim(env.getProperty(PREFIX + ".server"));
        String app = trim(env.getProperty(PREFIX + ".app"));
        b.app = app.isEmpty() ? trim(env.getProperty("spring.application.name")) : app;
        b.token = trim(env.getProperty(PREFIX + ".token"));
        b.bind = trim(env.getProperty(PREFIX + ".bind"));
        String port = trim(env.getProperty(PREFIX + ".port"));
        try {
            b.port = port.isEmpty() ? DEFAULT_PORT : Integer.parseInt(port);
        } catch (NumberFormatException e) {
            throw new IllegalArgumentException("job-center.port 须为 0 到 65535 的整数，当前为 \"" + port + "\"");
        }
        b.advertise = trim(env.getProperty(PREFIX + ".advertise"));
        String name = trim(env.getProperty(PREFIX + ".instance-name"));
        b.instanceName = name.isEmpty() ? hostname() : name;
        b.version = trim(env.getProperty(PREFIX + ".version"));
        String shutdown = trim(env.getProperty(PREFIX + ".shutdown-timeout"));
        b.shutdownTimeout = shutdown.isEmpty() ? DEFAULT_SHUTDOWN_TIMEOUT : parseDuration(shutdown);
        String autoCreate = trim(env.getProperty(PREFIX + ".auto-create"));
        if (!autoCreate.isEmpty()) {
            b.autoCreate = parseBoolean(autoCreate);
        }
        b.timezone = trim(env.getProperty(PREFIX + ".timezone"));
        String retention = trim(env.getProperty(PREFIX + ".retention-days"));
        try {
            b.retentionDays = retention.isEmpty() ? 0 : Integer.parseInt(retention);
        } catch (NumberFormatException e) {
            throw new IllegalArgumentException(
                    "job-center.retention-days 须为 1 到 3650 的整数（-1 表示永久保留），当前为 \"" + retention + "\"");
        }
        b.logLevel = trim(env.getProperty(PREFIX + ".log-level")).toLowerCase(Locale.ROOT);
        String maxReport = trim(env.getProperty(PREFIX + ".max-report-bytes"));
        try {
            b.maxReportBytes = maxReport.isEmpty() ? 0 : parseByteSize(maxReport);
        } catch (IllegalArgumentException e) {
            throw new IllegalArgumentException("job-center.max-report-bytes 须为字节数，可带单位 KB、MB（写法为 65536、512KB、1.5MB），当前为 \""
                    + maxReport + "\"", e);
        }
        return b.build();
    }

    /**
     * 开关的取值：true、on、yes、1 视为开启，false、off、no、0 视为关闭（不区分大小写，与 {@link #isDisabled} 规则相同）。
     * 其他值抛出 IllegalArgumentException，错误信息中包含原始值。
     */
    static boolean parseBoolean(String value) {
        String v = value.trim();
        if (isDisabled(v)) {
            return false;
        }
        v = v.toLowerCase(Locale.ROOT);
        if ("true".equals(v) || "on".equals(v) || "yes".equals(v) || "1".equals(v)) {
            return true;
        }
        throw new IllegalArgumentException("开关的值 \"" + value + "\" 无法识别（应为 true 或 false）");
    }

    /** job-center.enabled 的取值：false、off、no、0（不区分大小写）视为关闭，其余（包括未配置）视为开启，与 Spring 的布尔转换规则相同。 */
    static boolean isDisabled(String value) {
        if (value == null) {
            return false;
        }
        String v = value.trim();
        return "false".equalsIgnoreCase(v) || "off".equalsIgnoreCase(v) || "no".equalsIgnoreCase(v) || "0".equals(v);
    }

    /** 从 Environment 读取配置并校验（配置了 server 时才校验）。 */
    public static JobCenterSettings fromEnvironment(Environment env) {
        JobCenterSettings s = from(env);
        s.validate();
        return s;
    }

    public static Builder builder() {
        return new Builder();
    }

    /**
     * 应用名或任务名的规则：字母、数字、点、下划线、连字符，1–63 位；点不能连续出现，也不能放在开头或结尾。
     * 与中心的规则一致：a..b、.a、a. 这类名字容易看错，也不像 Java 包名和类名的写法。
     */
    public static boolean isValidName(String name) {
        if (name == null || name.isEmpty() || name.length() > 63
                || name.charAt(0) == '.' || name.charAt(name.length() - 1) == '.' || name.contains("..")) {
            return false;
        }
        for (int i = 0; i < name.length(); i++) {
            char c = name.charAt(i);
            if (!(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-')) {
                return false;
            }
        }
        return true;
    }

    /** 中心下发的 runId 的规则：字母、数字、下划线、连字符，1–64 位。 */
    public static boolean isValidRunId(String runId) {
        return runId != null && RUN_ID.matcher(runId).matches();
    }

    /**
     * 解析时间长度。写法如 {@code 500ms}、{@code 10s}、{@code 1m30s}、{@code 2h}，可带小数，可多段连写；
     * 只写数字按秒计。格式错误时抛出 IllegalArgumentException，错误信息中包含原始值。
     */
    public static Duration parseDuration(String text) {
        if (text == null) {
            throw new IllegalArgumentException("时间长度不得为空");
        }
        String s = text.trim();
        if (s.isEmpty()) {
            throw new IllegalArgumentException("时间长度不得为空");
        }
        Matcher m = DURATION_PART.matcher(s);
        long nanos = 0;
        int end = 0;
        boolean any = false;
        while (end < s.length()) {
            if (!m.find() || m.start() != end) {
                throw new IllegalArgumentException("时间长度 \"" + text + "\" 无法识别（写法为 500ms、10s、1m30s、2h，只写数字按秒计）");
            }
            String number = m.group(1);
            String unit = m.group(2) == null ? "s" : m.group(2);
            double value;
            try {
                value = Double.parseDouble(number);
            } catch (NumberFormatException e) {
                throw new IllegalArgumentException("时间长度 \"" + text + "\" 无法识别（数字格式错误）");
            }
            double mult;
            switch (unit) {
                case "ms":
                    mult = 1_000_000.0;
                    break;
                case "s":
                    mult = 1_000_000_000.0;
                    break;
                case "m":
                    mult = 60_000_000_000.0;
                    break;
                default:
                    mult = 3_600_000_000_000.0;
            }
            double n = value * mult;
            if (Double.isInfinite(n) || n > Long.MAX_VALUE - (double) nanos) {
                throw new IllegalArgumentException("时间长度 \"" + text + "\" 超出范围");
            }
            nanos += Math.round(n);
            any = true;
            end = m.end();
        }
        if (!any) {
            throw new IllegalArgumentException("时间长度 \"" + text + "\" 无法识别（写法为 500ms、10s、1m30s、2h，只写数字按秒计）");
        }
        if (nanos < 0) {
            throw new IllegalArgumentException("时间长度 \"" + text + "\" 不得为负数");
        }
        return Duration.ofNanos(nanos);
    }

    /**
     * 解析字节数（job-center.max-report-bytes 的写法）。纯数字按字节计，也可带单位 KB、MB（不区分大小写，
     * 数字与单位之间允许空白），如 {@code 65536}、{@code 512KB}、{@code 1.5MB}；KB 按 1024 算，MB 按 1024×1024 算，
     * 换算结果须为整数。格式错误时抛出 IllegalArgumentException，错误信息中包含原始值。
     */
    static int parseByteSize(String text) {
        if (text == null || text.trim().isEmpty()) {
            throw new IllegalArgumentException("字节数不得为空");
        }
        String s = text.trim();
        Matcher m = BYTE_SIZE.matcher(s);
        if (!m.matches()) {
            throw new IllegalArgumentException("字节数 \"" + text + "\" 无法识别（写法为 65536、512KB、1.5MB，纯数字按字节计）");
        }
        String unit = m.group(2) == null ? "" : m.group(2).toUpperCase(Locale.ROOT);
        BigDecimal mult = "KB".equals(unit) ? BigDecimal.valueOf(1024) : "MB".equals(unit) ? BigDecimal.valueOf(1L << 20) : BigDecimal.ONE;
        BigDecimal bytes = new BigDecimal(m.group(1)).multiply(mult);
        if (bytes.stripTrailingZeros().scale() > 0) {
            throw new IllegalArgumentException("字节数 \"" + text + "\" 换算后不是整数字节（写法为 65536、512KB、1.5MB）");
        }
        if (bytes.compareTo(BigDecimal.valueOf(Integer.MAX_VALUE)) > 0) {
            throw new IllegalArgumentException("字节数 \"" + text + "\" 超出范围");
        }
        return bytes.intValue();
    }

    /** 拆分 host:port，支持 [::1]:9700 写法。无法拆分时返回 null。 */
    static String[] parseHostPort(String text) {
        if (text == null) {
            return null;
        }
        String s = text.trim();
        if (s.isEmpty()) {
            return null;
        }
        String host;
        String port;
        if (s.startsWith("[")) {
            int close = s.indexOf(']');
            if (close < 0 || close + 1 >= s.length() || s.charAt(close + 1) != ':') {
                return null;
            }
            host = s.substring(1, close);
            port = s.substring(close + 2);
        } else {
            int colon = s.lastIndexOf(':');
            if (colon < 0 || s.indexOf(':') != colon) {
                return null;
            }
            host = s.substring(0, colon);
            port = s.substring(colon + 1);
        }
        if (host.isEmpty() || !isPort(port)) {
            return null;
        }
        return new String[] {host, port};
    }

    private static boolean isPort(String port) {
        if (port.isEmpty() || port.length() > 5) {
            return false;
        }
        for (int i = 0; i < port.length(); i++) {
            char c = port.charAt(i);
            if (c < '0' || c > '9') {
                return false;
            }
        }
        int p = Integer.parseInt(port);
        return p >= 1 && p <= 65535;
    }

    /** 本机主机名：只查询一次并缓存（查询可能需要等待 DNS）。 */
    private static volatile String hostname;

    private static String hostname() {
        String h = hostname;
        if (h != null) {
            return h;
        }
        try {
            String found = InetAddress.getLocalHost().getHostName();
            h = found == null || found.isEmpty() ? "localhost" : found;
        } catch (UnknownHostException e) {
            h = "localhost";
        }
        hostname = h;
        return h;
    }

    private static String trim(String s) {
        return s == null ? "" : s.trim();
    }

    /**
     * 校验配置。未配置 server 时不检查其余项（执行器不启动）；配置了则逐项检查，有误时抛出 IllegalArgumentException，
     * 错误信息中注明具体配置项及原因。
     * 例外是 job-center.port、job-center.shutdown-timeout、job-center.retention-days、job-center.max-report-bytes 和
     * job-center.auto-create：这些项在 {@link #from} 中即需解析为数字、时间长度、字节数和开关，无法解析时无论是否配置 server
     * 均直接报错——携带未被发现的错误配置运行，后果更严重。
     */
    public void validate() {
        if (server.isEmpty()) {
            return;
        }
        URL url;
        try {
            url = new URL(server);
        } catch (MalformedURLException e) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（写法为 http://主机:端口）");
        }
        if (!"http".equals(url.getProtocol()) && !"https".equals(url.getProtocol())) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（仅支持 http 或 https）");
        }
        if (url.getHost().isEmpty()) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（没有主机名）");
        }
        if (url.getQuery() != null || url.getRef() != null || url.getUserInfo() != null) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（只写协议、主机和端口，不带查询参数、#片段或用户名密码）");
        }
        if (app.isEmpty()) {
            throw new IllegalArgumentException("应用名未配置（job-center.app 或 spring.application.name 至少配置一个）");
        }
        if (!isValidName(app)) {
            throw new IllegalArgumentException("应用名 \"" + app + "\" 不合法（字母、数字、点、下划线、连字符，1–63 位，点不能连续出现或放在首尾）");
        }
        if (token.isEmpty()) {
            throw new IllegalArgumentException("执行器令牌未配置（job-center.token）");
        }
        for (int i = 0; i < token.length(); i++) {
            if (Character.isWhitespace(token.charAt(i))) {
                throw new IllegalArgumentException("执行器令牌不得包含空白字符");
            }
        }
        if (token.length() < MIN_TOKEN_LENGTH) {
            throw new IllegalArgumentException("执行器令牌长度不足：至少 " + MIN_TOKEN_LENGTH + " 个字符，当前为 " + token.length() + " 个");
        }
        if (port < 0 || port > 65535) {
            throw new IllegalArgumentException("执行器监听端口 " + port + " 不合法（0 到 65535，0 表示自动选择）");
        }
        if (!advertise.isEmpty() && parseHostPort(advertise) == null) {
            throw new IllegalArgumentException("job-center.advertise \"" + advertise + "\" 不合法（写法为中心可访问的 host:port）");
        }
        if (shutdownTimeout == null || shutdownTimeout.isNegative()) {
            throw new IllegalArgumentException("job-center.shutdown-timeout 不得为负数");
        }
        if (!timezone.isEmpty()) {
            try {
                ZoneId.of(timezone);
            } catch (DateTimeException e) {
                throw new IllegalArgumentException("job-center.timezone \"" + timezone + "\" 无法识别（写法为 Asia/Shanghai 等时区名）");
            }
        }
        // 0 表示未配置：使用中心的默认值
        if (retentionDays != 0 && retentionDays != -1 && (retentionDays < 1 || retentionDays > 3650)) {
            throw new IllegalArgumentException("job-center.retention-days 须为 1 到 3650（-1 表示永久保留），当前为 " + retentionDays);
        }
        if (!logLevel.isEmpty() && levelRank(logLevel) < 0) {
            throw new IllegalArgumentException("job-center.log-level \"" + logLevel + "\" 无法识别（可选 debug、info、warn、error）");
        }
        // 0 表示未配置：使用默认值
        if (maxReportBytes != 0 && (maxReportBytes < MIN_REPORT_BYTES || maxReportBytes > MAX_REPORT_BYTES)) {
            throw new IllegalArgumentException("job-center.max-report-bytes 须为 " + MIN_REPORT_BYTES + " 到 " + MAX_REPORT_BYTES
                    + " 字节（64KB 到 16MB），当前为 " + maxReportBytes);
        }
    }

    /** 日志级别顺序：debug 为 0，info 为 1，warn 为 2，error 为 3；无法识别时返回 -1。 */
    static int levelRank(String level) {
        for (int i = 0; i < LEVELS.length; i++) {
            if (LEVELS[i].equals(level)) {
                return i;
            }
        }
        return -1;
    }

    /** 任务日志记录的最低级别，见 {@link #levelRank(String)}。未配置 log-level 时为 info。 */
    public int minLevel() {
        return logLevel.isEmpty() ? levelRank("info") : levelRank(logLevel);
    }

    /** 中心地址，已去掉首尾空白和末尾斜杠。未配置时为空串。 */
    public String server() {
        return server;
    }

    public boolean enabled() {
        return enabled;
    }

    public String app() {
        return app;
    }

    public String token() {
        return token;
    }

    /** 只监听的网卡（IP），空串表示监听所有网卡。 */
    public String bind() {
        return bind;
    }

    public int port() {
        return port;
    }

    /** 手动指定的对外地址，空串表示自动推断。 */
    public String advertise() {
        return advertise;
    }

    public String instanceName() {
        return instanceName;
    }

    public String version() {
        return version;
    }

    public Duration shutdownTimeout() {
        return shutdownTimeout;
    }

    /** 执行器已上报但中心尚未注册的任务是否自动注册。 */
    public boolean autoCreate() {
        return autoCreate;
    }

    /** 应用的任务按哪个时区计算定时表达式，空串表示 UTC。 */
    public String timezone() {
        return timezone;
    }

    /** 应用的执行记录保留天数：0 表示默认 30 天，-1 表示永久保留。 */
    public int retentionDays() {
        return retentionDays;
    }

    /** 任务日志记录的最低级别，空串表示 info。 */
    public String logLevel() {
        return logLevel;
    }

    /** 单次推送日志、上报结果的请求体上限（字节），未配置时为默认值 {@link #DEFAULT_MAX_REPORT_BYTES}。 */
    public int maxReportBytes() {
        return maxReportBytes == 0 ? DEFAULT_MAX_REPORT_BYTES : maxReportBytes;
    }

    /** 不含令牌的摘要，用于日志输出。 */
    @Override
    public String toString() {
        return "server=" + server + " app=" + app + " port=" + port + " advertise=" + advertise
                + " instanceName=" + instanceName + " version=" + version + " shutdownTimeout=" + shutdownTimeout
                + " autoCreate=" + autoCreate + " timezone=" + timezone + " retentionDays=" + retentionDays
                + " logLevel=" + logLevel + " maxReportBytes=" + maxReportBytes();
    }

    /** 逐步构建配置，用于测试和不使用 Spring 的场景。 */
    public static final class Builder {
        private boolean enabled = true;
        private String server = "";
        private String app = "";
        private String token = "";
        private String bind = "";
        private int port = DEFAULT_PORT;
        private String advertise = "";
        /** null 表示未设置，创建对象时才查询主机名。 */
        private String instanceName;
        private String version = "";
        private Duration shutdownTimeout = DEFAULT_SHUTDOWN_TIMEOUT;
        private boolean autoCreate;
        private String timezone = "";
        private int retentionDays;
        private String logLevel = "";
        /** 0 表示未设置，使用默认值。 */
        private int maxReportBytes;

        public Builder enabled(boolean value) {
            this.enabled = value;
            return this;
        }

        public Builder server(String value) {
            this.server = trim(value);
            return this;
        }

        public Builder app(String value) {
            this.app = trim(value);
            return this;
        }

        public Builder token(String value) {
            this.token = trim(value);
            return this;
        }

        public Builder bind(String value) {
            this.bind = trim(value);
            return this;
        }

        public Builder port(int value) {
            this.port = value;
            return this;
        }

        public Builder advertise(String value) {
            this.advertise = trim(value);
            return this;
        }

        public Builder instanceName(String value) {
            this.instanceName = trim(value);
            return this;
        }

        public Builder version(String value) {
            this.version = trim(value);
            return this;
        }

        public Builder shutdownTimeout(Duration value) {
            this.shutdownTimeout = value;
            return this;
        }

        public Builder shutdownTimeout(String value) {
            this.shutdownTimeout = parseDuration(value);
            return this;
        }

        public Builder autoCreate(boolean value) {
            this.autoCreate = value;
            return this;
        }

        public Builder timezone(String value) {
            this.timezone = trim(value);
            return this;
        }

        public Builder retentionDays(int value) {
            this.retentionDays = value;
            return this;
        }

        public Builder logLevel(String value) {
            this.logLevel = trim(value).toLowerCase(Locale.ROOT);
            return this;
        }

        /** 单次推送日志、上报结果的请求体上限（字节），0 表示未设置，使用默认值；范围见 {@link #MIN_REPORT_BYTES}。 */
        public Builder maxReportBytes(int value) {
            this.maxReportBytes = value;
            return this;
        }

        /** 同 {@link #maxReportBytes(int)}，写法如 512KB、1.5MB，纯数字按字节计；留空表示未设置。 */
        public Builder maxReportBytes(String value) {
            this.maxReportBytes = trim(value).isEmpty() ? 0 : parseByteSize(value);
            return this;
        }

        /** 设置中心地址并去掉末尾斜杠。 */
        public Builder center(String value) {
            return server(value);
        }

        /** 不校验，只构建对象。校验见 {@link JobCenterSettings#validate()}。 */
        public JobCenterSettings build() {
            String s = server;
            while (s.endsWith("/")) {
                s = s.substring(0, s.length() - 1);
            }
            server = s;
            if (instanceName == null || instanceName.isEmpty()) {
                instanceName = hostname();
            }
            return new JobCenterSettings(this);
        }
    }
}
