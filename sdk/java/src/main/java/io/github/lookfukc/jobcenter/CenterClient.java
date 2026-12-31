package io.github.lookfukc.jobcenter;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * 调用调度中心的 HTTP 客户端。只使用 JDK 的 HttpURLConnection，不跟随重定向（避免令牌头发送到其他主机），
 * 连接和读取超时各为 10 秒，单次调用的总时长上限同为 10 秒。
 *
 * <p>应答格式为 {@code {"code":200,"msg":"ok","data":...}}：HTTP 状态为 200 且 code 为 200 时视为成功，其余情况均抛出
 * {@link ApiException}。
 */
final class CenterClient {
    static final String TOKEN_HEADER = "X-Job-Center-Token";
    /** 连接、读取及单次调用总时长的上限。 */
    static final Duration TIMEOUT = Duration.ofSeconds(10);
    /** 中心应答的最大读取字节数，超过视为读取失败。 */
    static final int MAX_RESPONSE_BYTES = 1 << 20;

    private final String base;
    private final String token;
    /** 用于总超时的看门狗：到期后断开连接，使阻塞的读操作返回。 */
    private final ScheduledExecutorService watchdog;

    CenterClient(String base, String token) {
        this.base = base;
        this.token = token;
        this.watchdog = Executors.newSingleThreadScheduledExecutor(daemonFactory("job-center-http-watchdog"));
    }

    /** 释放看门狗线程。执行器停止时调用。 */
    void close() {
        watchdog.shutdownNow();
    }

    /** 心跳。返回中心要求的间隔秒数（≤0 时按 30 秒处理）。 */
    long heartbeat(Map<String, Object> payload) throws ApiException {
        Object data = call("POST", "/api/v1/executor/heartbeat", payload);
        if (!(data instanceof Map)) {
            throw ApiException.transport("调度中心应答无法解析: 心跳应答不是对象", null);
        }
        @SuppressWarnings("unchecked")
        Map<String, Object> m = (Map<String, Object>) data;
        try {
            return Json.integral(m, "heartbeatSec", 0);
        } catch (RuntimeException e) {
            throw ApiException.transport("调度中心应答无法解析: " + e.getMessage(), e);
        }
    }

    /** 推送一批日志。 */
    Object pushLogs(String runId, List<Object> lines) throws ApiException {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("lines", lines);
        return call("POST", "/api/v1/executor/runs/" + runId + "/logs", body);
    }

    /** 上报结果。 */
    Object report(String runId, Map<String, Object> body) throws ApiException {
        return call("POST", "/api/v1/executor/runs/" + runId + "/report", body);
    }

    /** 上报结果，本次最多等待 timeoutMillis（关闭时等待时间有限）。 */
    Object report(String runId, Map<String, Object> body, long timeoutMillis) throws ApiException {
        return call("POST", "/api/v1/executor/runs/" + runId + "/report", body, timeoutMillis);
    }

    /**
     * 发送一个请求，成功时返回 data（可能为 null）。
     *
     * @throws ApiException 无法连接，或中心返回非 200
     */
    Object call(String method, String path, Object body) throws ApiException {
        return call(method, path, body, TIMEOUT.toMillis());
    }

    private Object call(String method, String path, Object body, long timeoutMillis) throws ApiException {
        long timeout = Math.max(1L, Math.min(timeoutMillis, TIMEOUT.toMillis()));
        HttpURLConnection conn = null;
        ScheduledFuture<?> guard = null;
        try {
            conn = (HttpURLConnection) new URL(base + path).openConnection();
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
                conn.disconnect();
            }
        }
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

    /** 应答的第一行，最多 200 个字符，超出部分以省略号结尾。用于日志。 */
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
