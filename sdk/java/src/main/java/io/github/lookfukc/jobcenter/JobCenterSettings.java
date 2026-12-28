package io.github.lookfukc.jobcenter;

import java.net.InetAddress;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.UnknownHostException;
import java.time.DateTimeException;
import java.time.Duration;
import java.time.ZoneId;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

import org.springframework.core.env.Environment;

/**
 * 执行器的配置。前缀 {@code job-center}，从 Spring 的 {@link Environment} 里读，所以环境变量
 * {@code JOB_CENTER_SERVER}、{@code JOB_CENTER_SHUTDOWN_TIMEOUT} 这类写法也能对上（Spring 的宽松匹配）。
 *
 * <p>配置项：
 * <table border="1">
 * <caption>配置项、默认值与说明</caption>
 * <tr><th>配置</th><th>默认</th><th>说明</th></tr>
 * <tr><td>job-center.enabled</td><td>true</td><td>false 时什么都不创建</td></tr>
 * <tr><td>job-center.server</td><td>无</td><td>调度中心地址。没配就不启动执行器，只打一行 WARN</td></tr>
 * <tr><td>job-center.app</td><td>spring.application.name</td><td>配了 server 就必须有</td></tr>
 * <tr><td>job-center.token</td><td>无</td><td>执行器接入令牌，至少 16 个字符，配了 server 就必须有</td></tr>
 * <tr><td>job-center.port</td><td>9700</td><td>执行器自己的监听端口，0 表示随便挑一个</td></tr>
 * <tr><td>job-center.bind</td><td>空</td><td>只监听某个网卡（IP）。空表示所有网卡</td></tr>
 * <tr><td>job-center.advertise</td><td>自动推断</td><td>报给中心的 host:port</td></tr>
 * <tr><td>job-center.instance-name</td><td>主机名</td><td>只是显示用</td></tr>
 * <tr><td>job-center.version</td><td>空</td><td>只是显示用</td></tr>
 * <tr><td>job-center.shutdown-timeout</td><td>10s</td><td>关闭时等任务收尾的时间。写法 {@code 500ms}、{@code 10s}、{@code 1m30s}、{@code 2h}，光写数字按秒算</td></tr>
 * <tr><td>job-center.auto-create</td><td>false</td><td>这个应用在中心那边的设置，随心跳报给中心：执行器上报了、中心库里还没有的任务要不要自动建档</td></tr>
 * <tr><td>job-center.timezone</td><td>空</td><td>这个应用的任务按哪个时区算时间表（{@code Asia/Shanghai} 这样）。空表示 UTC</td></tr>
 * <tr><td>job-center.retention-days</td><td>30</td><td>这个应用的执行记录和日志在中心保留多少天，1–3650；{@code -1} 表示一直留着</td></tr>
 * <tr><td>job-center.log-level</td><td>info</td><td>任务日志报到中心的最低级别：debug、info、warn、error。低于它的不记、不报</td></tr>
 * </table>
 *
 * <p>配了 server 时其余配置有错（令牌太短、端口越界……）会直接报错，应用起不来——带着错配置静默跑起来比启动失败更糟。
 * 这个类是不可变的，可以在多个线程里用。
 */
public final class JobCenterSettings {
    /** 配置前缀。 */
    public static final String PREFIX = "job-center";
    /** 执行器默认监听端口。 */
    public static final int DEFAULT_PORT = 9700;
    /** 关闭时默认等任务收尾的时间。 */
    public static final Duration DEFAULT_SHUTDOWN_TIMEOUT = Duration.ofSeconds(10);
    /** 接入令牌最短长度。 */
    public static final int MIN_TOKEN_LENGTH = 16;
    /** 执行记录默认保留的天数。 */
    public static final int DEFAULT_RETENTION_DAYS = 30;
    /** 日志级别的先后：debug 最低，error 最高。 */
    static final String[] LEVELS = { "debug", "info", "warn", "error" };

    private static final Pattern NAME = Pattern.compile("[A-Za-z0-9._-]{1,63}");
    private static final Pattern RUN_ID = Pattern.compile("[A-Za-z0-9_-]{1,64}");
    // 一段是「数字 + 可选的单位」。数字和单位之间不留空白（"1 s 2" 不算 1 秒半截话），段与段之间可以有空格。
    private static final Pattern DURATION_PART = Pattern.compile("\\s*(\\d+(?:\\.\\d+)?)(ms|s|m|h)?");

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
    /** 0 表示用默认值，-1 表示一直留着，其余是 1–3650。 */
    private final int retentionDays;
    /** 空串表示 info。 */
    private final String logLevel;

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
    }

    /** 从 Spring 的 Environment 里读配置。只读不算，校验在 {@link #validate()}。 */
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
            throw new IllegalArgumentException("job-center.port 要是 0 到 65535 的整数，现在是 \"" + port + "\"");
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
                    "job-center.retention-days 要是 1 到 3650 的整数（-1 表示一直留着），现在是 \"" + retention + "\"");
        }
        b.logLevel = trim(env.getProperty(PREFIX + ".log-level")).toLowerCase(Locale.ROOT);
        return b.build();
    }

    /**
     * 开关的取值：true、on、yes、1 算开，false、off、no、0 算关（不分大小写，和 {@link #isDisabled} 同一个规矩）。
     * 别的值抛 IllegalArgumentException，错误信息里带上原文。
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
        throw new IllegalArgumentException("开关的值 \"" + value + "\" 不认识（写 true 或者 false）");
    }

    /** job-center.enabled 的取值：false、off、no、0（不分大小写）算关，其余（包括没配）都算开，和 Spring 的布尔转换一个规矩。 */
    static boolean isDisabled(String value) {
        if (value == null) {
            return false;
        }
        String v = value.trim();
        return "false".equalsIgnoreCase(v) || "off".equalsIgnoreCase(v) || "no".equalsIgnoreCase(v) || "0".equals(v);
    }

    /** 从 Environment 里读配置并校验（配了 server 才校验）。 */
    public static JobCenterSettings fromEnvironment(Environment env) {
        JobCenterSettings s = from(env);
        s.validate();
        return s;
    }

    public static Builder builder() {
        return new Builder();
    }

    /** 应用名或任务名的规则：字母、数字、点、下划线、连字符，1–63 位。 */
    public static boolean isValidName(String name) {
        return name != null && NAME.matcher(name).matches();
    }

    /** 中心发来的 runId 的规则：字母、数字、下划线、连字符，1–64 位。 */
    public static boolean isValidRunId(String runId) {
        return runId != null && RUN_ID.matcher(runId).matches();
    }

    /**
     * 解析时间长度。写法像 {@code 500ms}、{@code 10s}、{@code 1m30s}、{@code 2h}，可以带小数，可以几段连着写；
     * 光写一个数字按秒算。写错了抛 IllegalArgumentException，错误信息里带上原文。
     */
    public static Duration parseDuration(String text) {
        if (text == null) {
            throw new IllegalArgumentException("时间长度不能为空");
        }
        String s = text.trim();
        if (s.isEmpty()) {
            throw new IllegalArgumentException("时间长度不能为空");
        }
        Matcher m = DURATION_PART.matcher(s);
        long nanos = 0;
        int end = 0;
        boolean any = false;
        while (end < s.length()) {
            if (!m.find() || m.start() != end) {
                throw new IllegalArgumentException("时间长度 \"" + text + "\" 不认识（写成 500ms、10s、1m30s、2h，光写数字按秒算）");
            }
            String number = m.group(1);
            String unit = m.group(2) == null ? "s" : m.group(2);
            double value;
            try {
                value = Double.parseDouble(number);
            } catch (NumberFormatException e) {
                throw new IllegalArgumentException("时间长度 \"" + text + "\" 不认识（数字写错了）");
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
                throw new IllegalArgumentException("时间长度 \"" + text + "\" 太长了");
            }
            nanos += Math.round(n);
            any = true;
            end = m.end();
        }
        if (!any) {
            throw new IllegalArgumentException("时间长度 \"" + text + "\" 不认识（写成 500ms、10s、1m30s、2h，光写数字按秒算）");
        }
        if (nanos < 0) {
            throw new IllegalArgumentException("时间长度 \"" + text + "\" 不能是负数");
        }
        return Duration.ofNanos(nanos);
    }

    /** 把 host:port 拆开，支持 [::1]:9700 这种写法。拆不开返回 null。 */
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

    /** 本机主机名。查一次就记下来（查它可能要等 DNS）。 */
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
     * 校验配置。没配 server 时其余项都不查（反正不启动）；配了就把每一项都查一遍，有错抛 IllegalArgumentException，
     * 错误信息里写清楚是哪一项、为什么错。
     * 例外是 job-center.port、job-center.shutdown-timeout、job-center.retention-days 和 job-center.auto-create：它们在 {@link #from} 里
     * 就要读成数字、时间长度和开关，写得读不出来时不管配没配 server 都直接报错——带着一个自己没发现的错配置跑起来更糟。
     */
    public void validate() {
        if (server.isEmpty()) {
            return;
        }
        URL url;
        try {
            url = new URL(server);
        } catch (MalformedURLException e) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（写成 http://主机:端口）");
        }
        if (!"http".equals(url.getProtocol()) && !"https".equals(url.getProtocol())) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（只能是 http 或 https）");
        }
        if (url.getHost().isEmpty()) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（没有主机名）");
        }
        if (url.getQuery() != null || url.getRef() != null || url.getUserInfo() != null) {
            throw new IllegalArgumentException("调度中心地址 \"" + server + "\" 不合法（只写协议、主机和端口，不带查询参数、#片段或用户名密码）");
        }
        if (app.isEmpty()) {
            throw new IllegalArgumentException("应用名没有配置（job-center.app 或 spring.application.name 至少配一个）");
        }
        if (!isValidName(app)) {
            throw new IllegalArgumentException("应用名 \"" + app + "\" 不合法（字母、数字、点、下划线、连字符，1–63 位）");
        }
        if (token.isEmpty()) {
            throw new IllegalArgumentException("执行器接入令牌没有配置（job-center.token）");
        }
        for (int i = 0; i < token.length(); i++) {
            if (Character.isWhitespace(token.charAt(i))) {
                throw new IllegalArgumentException("执行器接入令牌不能包含空白字符");
            }
        }
        if (token.length() < MIN_TOKEN_LENGTH) {
            throw new IllegalArgumentException("执行器接入令牌太短，至少 " + MIN_TOKEN_LENGTH + " 个字符，现在是 " + token.length() + " 个");
        }
        if (port < 0 || port > 65535) {
            throw new IllegalArgumentException("执行器监听端口 " + port + " 不合法（0 到 65535，0 表示随便挑一个）");
        }
        if (!advertise.isEmpty() && parseHostPort(advertise) == null) {
            throw new IllegalArgumentException("job-center.advertise \"" + advertise + "\" 不合法（写成中心能访问到的 host:port）");
        }
        if (shutdownTimeout == null || shutdownTimeout.isNegative()) {
            throw new IllegalArgumentException("job-center.shutdown-timeout 不能是负数");
        }
        if (!timezone.isEmpty()) {
            try {
                ZoneId.of(timezone);
            } catch (DateTimeException e) {
                throw new IllegalArgumentException("job-center.timezone \"" + timezone + "\" 不认识（写成 Asia/Shanghai 这样的时区名）");
            }
        }
        // 0 是没写：用中心的默认值
        if (retentionDays != 0 && retentionDays != -1 && (retentionDays < 1 || retentionDays > 3650)) {
            throw new IllegalArgumentException("job-center.retention-days 只能是 1 到 3650（-1 表示一直留着），现在是 " + retentionDays);
        }
        if (!logLevel.isEmpty() && levelRank(logLevel) < 0) {
            throw new IllegalArgumentException("job-center.log-level \"" + logLevel + "\" 不认识（可选 debug、info、warn、error）");
        }
    }

    /** 日志级别的先后：debug 是 0，info 是 1，warn 是 2，error 是 3；不认识返回 -1。 */
    static int levelRank(String level) {
        for (int i = 0; i < LEVELS.length; i++) {
            if (LEVELS[i].equals(level)) {
                return i;
            }
        }
        return -1;
    }

    /** 任务日志记的最低级别，见 {@link #levelRank(String)}。没配 log-level 时是 info。 */
    public int minLevel() {
        return logLevel.isEmpty() ? levelRank("info") : levelRank(logLevel);
    }

    /** 中心地址，已经去掉首尾空白和末尾的斜杠。没配就是空串。 */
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

    /** 只监听的网卡（IP），空串表示所有网卡。 */
    public String bind() {
        return bind;
    }

    public int port() {
        return port;
    }

    /** 手工指定的对外地址，空串表示自动推断。 */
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

    /** 执行器上报了、中心库里还没有的任务要不要自动建档。 */
    public boolean autoCreate() {
        return autoCreate;
    }

    /** 这个应用的任务按哪个时区算时间表，空串表示 UTC。 */
    public String timezone() {
        return timezone;
    }

    /** 这个应用的执行记录保留多少天：0 是默认的 30 天，-1 是一直留着。 */
    public int retentionDays() {
        return retentionDays;
    }

    /** 任务日志记的最低级别，空串表示 info。 */
    public String logLevel() {
        return logLevel;
    }

    /** 不带令牌的摘要，打日志用。 */
    @Override
    public String toString() {
        return "server=" + server + " app=" + app + " port=" + port + " advertise=" + advertise
                + " instanceName=" + instanceName + " version=" + version + " shutdownTimeout=" + shutdownTimeout
                + " autoCreate=" + autoCreate + " timezone=" + timezone + " retentionDays=" + retentionDays
                + " logLevel=" + logLevel;
    }

    /** 一步步拼配置，测试和不走 Spring 的场合用。 */
    public static final class Builder {
        private boolean enabled = true;
        private String server = "";
        private String app = "";
        private String token = "";
        private String bind = "";
        private int port = DEFAULT_PORT;
        private String advertise = "";
        /** null 表示没设，建对象时才去查主机名。 */
        private String instanceName;
        private String version = "";
        private Duration shutdownTimeout = DEFAULT_SHUTDOWN_TIMEOUT;
        private boolean autoCreate;
        private String timezone = "";
        private int retentionDays;
        private String logLevel = "";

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

        /** 中心地址去掉末尾的斜杠。 */
        public Builder center(String value) {
            return server(value);
        }

        /** 不校验，只拼出对象。校验用 {@link JobCenterSettings#validate()}。 */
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
