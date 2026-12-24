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
 * 调调度中心的 HTTP 客户端。只用 JDK 的 HttpURLConnection，不走重定向（令牌头不能跟着跑到别的主机去），
 * 连接和读取各 10 秒，整个调用也有 10 秒的总上限（和 Go SDK 一样）。
 *
 * <p>应答的格式是 {@code {"code":200,"msg":"ok","data":...}}：HTTP 状态是 200 且 code 是 200 才算成功，其余都变成
 * {@link ApiException}。
 */
final class CenterClient {
    static final String TOKEN_HEADER = "X-Job-Center-Token";
    /** 连接、读取、整个调用的时间上限。 */
    static final Duration TIMEOUT = Duration.ofSeconds(10);
    /** 中心的应答最多读这么多，再多就当读不出来。 */
    static final int MAX_RESPONSE_BYTES = 1 << 20;

    private final String base;
    private final String token;
    /** 总超时用的看门狗：到点就把连接断掉，让卡住的读返回。 */
    private final ScheduledExecutorService watchdog;

    CenterClient(String base, String token) {
        this.base = base;
        this.token = token;
        this.watchdog = Executors.newSingleThreadScheduledExecutor(daemonFactory("job-center-http-watchdog"));
    }

    /** 释放看门狗线程。执行器停掉时调。 */
    void close() {
        watchdog.shutdownNow();
    }

    /** 心跳。返回中心要求的间隔秒数（≤0 当 30 秒）。 */
    long heartbeat(Map<String, Object> payload) throws ApiException {
        Object data = call("POST", "/api/v1/executor/heartbeat", payload);
        if (!(data instanceof Map)) {
            throw ApiException.transport("调度中心的应答读不出来: 心跳应答不是对象", null);
        }
        @SuppressWarnings("unchecked")
        Map<String, Object> m = (Map<String, Object>) data;
        try {
            return Json.integral(m, "heartbeatSec", 0);
        } catch (RuntimeException e) {
            throw ApiException.transport("调度中心的应答读不出来: " + e.getMessage(), e);
        }
    }

    /** 推一批日志。 */
    Object pushLogs(String runId, List<Object> lines) throws ApiException {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("lines", lines);
        return call("POST", "/api/v1/executor/runs/" + runId + "/logs", body);
    }

    /** 报结果。 */
    Object report(String runId, Map<String, Object> body) throws ApiException {
        return call("POST", "/api/v1/executor/runs/" + runId + "/report", body);
    }

    /** 报结果，但这次最多等 timeoutMillis（关闭时等不了太久）。 */
    Object report(String runId, Map<String, Object> body, long timeoutMillis) throws ApiException {
        return call("POST", "/api/v1/executor/runs/" + runId + "/report", body, timeoutMillis);
    }

    /**
     * 发一个请求，成功返回 data（可能为 null）。
     *
     * @throws ApiException 没联系上，或者中心回的不是 200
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
                // 不开 streaming：带请求体的流式请求碰到 401/407 时，JDK 内部会抛异常并丢掉应答正文，
                // 中心回的「令牌不对」的说明就读不到了。请求都不大，先攒在内存里没有代价。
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
            // JSON 写不出来、URL 不对之类的，都当联系不上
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

    /** 按 HTTP 状态和应答信封判断成功还是失败。 */
    private static Object unwrap(int httpStatus, String text) throws ApiException {
        Map<String, Object> envelope;
        try {
            envelope = Json.parseObject(text);
        } catch (RuntimeException e) {
            if (httpStatus != 200) {
                throw ApiException.api(httpStatus, snippet(text));
            }
            throw ApiException.transport("调度中心的应答读不出来: " + e.getMessage(), e);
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
            throw ApiException.transport("调度中心的应答读不出来: " + e.getMessage(), e);
        }
        if (httpStatus != 200) {
            throw ApiException.api((int) httpStatus, msg == null || msg.isEmpty() || code == 0 ? snippet(text) : msg);
        }
        if (code != 200) {
            throw ApiException.api((int) code, msg);
        }
        return envelope.get("data");
    }

    /** 应答的第一行，最多 200 个字符，再多加个省略号。打日志用。 */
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
                    throw new IOException("调度中心的应答超过 1 MB");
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
