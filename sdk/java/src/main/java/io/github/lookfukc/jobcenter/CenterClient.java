package io.github.lookfukc.jobcenter;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * 调用调度中心的 HTTP 客户端：只使用 JDK 的 HttpURLConnection，不跟随重定向（避免令牌头发送到其他主机），
 * 连接和读取超时各为 10 秒，单次调用的总时长上限同为 10 秒。
 *
 * <p>应答格式为 {@code {"code":200,"msg":"ok","data":...}}：HTTP 状态为 200 且 code 为 200 时视为成功，其余情况均抛出
 * {@link ApiException}。
 */
final class CenterClient {
    static final String TOKEN_HEADER = "X-Job-Center-Token";
    /** 连接、读取及单次调用总时长的上限 */
    static final Duration TIMEOUT = Duration.ofSeconds(10);
    /** 中心应答的最大读取字节数，超过视为读取失败。 */
    static final int MAX_RESPONSE_BYTES = 1 << 20;
    /** 支持任务依赖（在代码里声明上游任务）的最低调度中心版本；更早的中心忽略声明的依赖，不报错。 */
    static final String MIN_VERSION_FOR_DEPS = "0.7.1";
    /** 版本号：major.minor.patch，可带前导 v，「-」之后的内容忽略。 */
    private static final Pattern VERSION = Pattern.compile("[vV]?(\\d{1,6})(?:\\.(\\d{1,6}))?(?:\\.(\\d{1,6}))?");

    /** 「调度中心版本过低」的警告整个进程只打一次。 */
    private static final AtomicBoolean VERSION_WARNED = new AtomicBoolean();
    private static final Log log = LogFactory.getLog(CenterClient.class);

    private final String base;
    private final String token;
    /** 用于总超时的看门狗：到期后断开连接，使阻塞的读操作返回。 */
    private final ScheduledExecutorService watchdog;
    /** 关闭后为 true：新的调用立即失败，不再发送。 */
    private volatile boolean closed;
    /** 停止推送后为 true：新的日志推送立即失败，结果上报不受影响。执行器开始关闭时置位。 */
    private volatile boolean pushesStopped;
    /** 正在发送的连接（值为是否日志推送）：关闭时逐个断开，阻塞在读写上的调用随即以 IOException 返回。 */
    private final Map<HttpURLConnection, Boolean> inFlight = new ConcurrentHashMap<>();

    CenterClient(String base, String token) {
        this.base = base;
        this.token = token;
        this.watchdog = Executors.newSingleThreadScheduledExecutor(daemonFactory("job-center-http-watchdog"));
    }

    /**
     * 开始关闭：之后的日志推送立即失败，正在推送的请求断开连接，不等它们超时；结果上报照常发送
     * （执行器关闭时还要上报未完成的任务）。执行器停止时先调用本方法，最后调用 {@link #close()}。
     */
    void stopPushes() {
        pushesStopped = true;
        for (Map.Entry<HttpURLConnection, Boolean> e : inFlight.entrySet()) {
            if (Boolean.TRUE.equals(e.getValue())) {
                e.getKey().disconnect();
            }
        }
    }

    /**
     * 关闭：之后的调用立即失败；正在发送的请求断开连接，不等它们超时；释放看门狗线程。执行器停止时调用。
     */
    void close() {
        closed = true;
        for (HttpURLConnection conn : inFlight.keySet()) {
            conn.disconnect();
        }
        watchdog.shutdownNow();
    }

    /** 比较令牌（按 UTF-8 字节），耗时不随第一个不同的字节位置变化。任一方为 null 时返回 false。 */
    static boolean tokenMatches(String expected, String got) {
        if (expected == null || got == null) {
            return false;
        }
        return MessageDigest.isEqual(expected.getBytes(StandardCharsets.UTF_8), got.getBytes(StandardCharsets.UTF_8));
    }

    /** 心跳：返回中心要求的间隔秒数（≤0 时按 30 秒处理）。 */
    long heartbeat(Map<String, Object> payload) throws ApiException {
        Object data = call("POST", "/api/v1/executor/heartbeat", payload);
        if (!(data instanceof Map)) {
            throw ApiException.transport("调度中心应答无法解析: 心跳应答不是对象", null);
        }
        @SuppressWarnings("unchecked")
        Map<String, Object> m = (Map<String, Object>) data;
        long sec;
        try {
            sec = Json.integral(m, "heartbeatSec", 0);
        } catch (RuntimeException e) {
            throw ApiException.transport("调度中心应答无法解析: " + e.getMessage(), e);
        }
        noteCenterVersion(m.get("version"), payload);
        return sec;
    }

    /**
     * 中心没有版本号（0.7.1 之前的中心）或版本低于 {@link #MIN_VERSION_FOR_DEPS} 时，声明的任务依赖不生效：
     * 清单中有任务声明了上游任务时打一条警告，整个进程只打一次。版本号无法解析（如 dev）时视为未知，不警告。
     *
     * @return 这次是否打了警告
     */
    boolean noteCenterVersion(Object version, Map<String, Object> payload) {
        String text = version instanceof String ? (String) version : null;
        if (!declaresUpstream(payload) || (version != null && !versionBelow(text, MIN_VERSION_FOR_DEPS))) {
            return false;
        }
        if (VERSION_WARNED.compareAndSet(false, true)) {
            log.warn("调度中心版本过低，不支持在代码里声明任务依赖，声明的上游暂不生效，请升级调度中心到 "
                    + MIN_VERSION_FOR_DEPS + " 及以上 center=" + base + " version=" + (text == null ? "缺失" : text));
            return true;
        }
        return false;
    }

    /** 仅供测试：清除已打过「调度中心版本过低」警告的标记。 */
    static void resetVersionWarning() {
        VERSION_WARNED.set(false);
    }

    /** 心跳正文的任务清单中是否有任务声明了上游任务。 */
    static boolean declaresUpstream(Map<String, Object> payload) {
        Object jobs = payload == null ? null : payload.get("jobs");
        if (!(jobs instanceof List)) {
            return false;
        }
        for (Object job : (List<?>) jobs) {
            Object upstream = job instanceof Map ? ((Map<?, ?>) job).get("upstream") : null;
            if (upstream instanceof List && !((List<?>) upstream).isEmpty()) {
                return true;
            }
        }
        return false;
    }

    /** 版本号是否低于 floor。缺失或无法解析的版本号返回 false。 */
    static boolean versionBelow(String version, String floor) {
        long v = versionCode(version);
        return v >= 0 && v < versionCode(floor);
    }

    /** 版本号换算为可比对的数（major、minor、patch 各占 6 位），缺失或无法解析时为 -1。 */
    static long versionCode(String version) {
        if (version == null) {
            return -1;
        }
        String s = version.trim();
        // 忽略 - 或 + 之后的内容（如 0.7.1-rc1、0.7.1+5 为 0.7.1）
        int cut = s.length();
        for (char sep : new char[] {'-', '+'}) {
            int i = s.indexOf(sep);
            if (i >= 0 && i < cut) {
                cut = i;
            }
        }
        s = s.substring(0, cut);
        Matcher m = VERSION.matcher(s);
        if (!m.matches()) {
            return -1;
        }
        return part(m.group(1)) * 1_000_000_000_000L + part(m.group(2)) * 1_000_000L + part(m.group(3));
    }

    private static long part(String digits) {
        return digits == null ? 0 : Long.parseLong(digits);
    }

    /** 推送一批日志。 */
    Object pushLogs(String runId, List<Object> lines) throws ApiException {
        return pushLogs(runId, lines, TIMEOUT.toMillis());
    }

    /** 推送一批日志，本次最多等待 timeoutMillis（上报结果时分批推送，受上报剩余时间限制）。 */
    Object pushLogs(String runId, List<Object> lines, long timeoutMillis) throws ApiException {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("lines", lines);
        return call("POST", "/api/v1/executor/runs/" + runId + "/logs", body, timeoutMillis, true);
    }

    /** 上报结果。 */
    Object report(String runId, Map<String, Object> body) throws ApiException {
        return report(runId, body, TIMEOUT.toMillis());
    }

    /** 上报结果，本次最多等待 timeoutMillis（关闭时等待时间有限）。 */
    Object report(String runId, Map<String, Object> body, long timeoutMillis) throws ApiException {
        return call("POST", "/api/v1/executor/runs/" + runId + "/report", body, timeoutMillis, false);
    }

    /**
     * 发送一个请求，成功时返回 data（可能为 null）。
     *
     * @throws ApiException 无法连接，或中心返回非 200
     */
    Object call(String method, String path, Object body) throws ApiException {
        return call(method, path, body, TIMEOUT.toMillis(), false);
    }

    private Object call(String method, String path, Object body, long timeoutMillis, boolean push) throws ApiException {
        if (closed || (push && pushesStopped)) {
            throw closedError();
        }
        long timeout = Math.max(1L, Math.min(timeoutMillis, TIMEOUT.toMillis()));
        HttpURLConnection conn = null;
        ScheduledFuture<?> guard = null;
        try {
            conn = (HttpURLConnection) new URL(base + path).openConnection();
            inFlight.put(conn, push);
            if (closed || (push && pushesStopped)) {
                // 与关闭同时发生：连接登记后才发现已关闭，不再发送
                throw closedError();
            }
            conn.setInstanceFollowRedirects(false);
            conn.setConnectTimeout((int) timeout);
            conn.setReadTimeout((int) timeout);
            conn.setRequestMethod(method);
            conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
            conn.setRequestProperty("Accept", "application/json");
            conn.setRequestProperty(TOKEN_HEADER, token);
            byte[] payload = null;
            if (body != null) {
                payload = Json.write(body).getBytes(StandardCharsets.UTF_8);
                conn.setDoOutput(true);
                // 不启用 streaming：带请求体的流式请求遇到 401/407 时，JDK 内部会抛出异常并丢弃应答正文，
                // 中心返回的「令牌无效」说明将无法读取。请求体较小，先缓存在内存中无额外开销。
            }
            final HttpURLConnection c = conn;
            guard = watchdog.schedule(() -> c.disconnect(), timeout, TimeUnit.MILLISECONDS);
            if (payload != null) {
                try (OutputStream out = conn.getOutputStream()) {
                    if (closed || (push && pushesStopped)) {
                        // 连接建立在关闭之前、正文尚未写出：不再发送
                        throw closedError();
                    }
                    out.write(payload);
                }
            }
            int status = conn.getResponseCode();
            InputStream in = status >= 400 ? conn.getErrorStream() : conn.getInputStream();
            String text = readAll(in);
            return unwrap(status, text);
        } catch (ApiException e) {
            throw e;
        } catch (IOException e) {
            throw ApiException.transport(describe(e), e);
        } catch (RuntimeException e) {
            // JSON 无法写出、URL 非法等情况均视为无法连接
            throw ApiException.transport(describe(e), e);
        } finally {
            if (guard != null) {
                guard.cancel(false);
            }
            if (conn != null) {
                inFlight.remove(conn);
                conn.disconnect();
            }
        }
    }

    private static ApiException closedError() {
        return ApiException.transport("执行器已关闭或正在关闭，不再向调度中心发送请求", null);
    }

    /** 根据 HTTP 状态和应答信封判断成功或失败。 */
    private static Object unwrap(int httpStatus, String text) throws ApiException {
        Map<String, Object> envelope;
        try {
            envelope = Json.parseObject(text);
        } catch (RuntimeException e) {
            if (httpStatus != 200) {
                throw ApiException.api(httpStatus, snippet(text));
            }
            throw ApiException.transport("调度中心应答无法解析: " + e.getMessage(), e);
        }
        long code;
        String msg;
        try {
            code = Json.integral(envelope, "code", 0);
            msg = Json.string(envelope, "msg");
        } catch (RuntimeException e) {
            if (httpStatus != 200) {
                throw ApiException.api(httpStatus, snippet(text));
            }
            throw ApiException.transport("调度中心应答无法解析: " + e.getMessage(), e);
        }
        if (httpStatus != 200) {
            throw ApiException.api((int) httpStatus, msg == null || msg.isEmpty() || code == 0 ? snippet(text) : msg);
        }
        if (code != 200) {
            throw ApiException.api((int) code, msg);
        }
        return envelope.get("data");
    }

    /** 应答的第一行，最多 200 个字符，超出部分以省略号结尾，用于日志。 */
    static String snippet(String text) {
        if (text == null) {
            return "";
        }
        String s = text;
        int nl = s.indexOf('\n');
        if (nl >= 0) {
            s = s.substring(0, nl);
        }
        s = s.trim();
        if (s.isEmpty()) {
            return "";
        }
        if (s.codePointCount(0, s.length()) > 200) {
            return s.substring(0, s.offsetByCodePoints(0, 200)) + "…";
        }
        return s;
    }

    private static String readAll(InputStream in) throws IOException {
        if (in == null) {
            return "";
        }
        try {
            ByteArrayOutputStream buf = new ByteArrayOutputStream();
            byte[] chunk = new byte[8192];
            int n;
            while ((n = in.read(chunk)) != -1) {
                if (buf.size() + n > MAX_RESPONSE_BYTES) {
                    throw new IOException("调度中心应答超过 1 MB");
                }
                buf.write(chunk, 0, n);
            }
            return new String(buf.toByteArray(), StandardCharsets.UTF_8);
        } finally {
            in.close();
        }
    }

    private static String describe(Exception e) {
        String m = e.getMessage();
        return m == null || m.isEmpty() ? e.getClass().getSimpleName() : m;
    }

    static ThreadFactory daemonFactory(String prefix) {
        AtomicInteger seq = new AtomicInteger();
        return r -> {
            Thread t = new Thread(r, prefix + "-" + seq.incrementAndGet());
            t.setDaemon(true);
            return t;
        };
    }
}
