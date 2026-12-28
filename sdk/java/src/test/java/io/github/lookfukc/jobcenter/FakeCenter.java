package io.github.lookfukc.jobcenter;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.BooleanSupplier;
import java.util.function.Supplier;

/**
 * 测试用的假调度中心：把执行器发来的请求都记下来，每个接口的应答可以随便编。
 * 成功一律回 {@code {"code":200,"msg":"ok","data":...}}，失败用真实的 HTTP 状态码，code 和它一样。
 */
final class FakeCenter {
    static final String HEARTBEAT = "/api/v1/executor/heartbeat";

    /** 执行器发来的一个请求。 */
    static final class Request {
        final String method;
        final String path;
        final Map<String, List<String>> headers = new LinkedHashMap<>();
        /** 解开成对象的 JSON 正文；解不开（或者没有正文）就是空 map，原文在 raw 里。 */
        final Map<String, Object> body;
        final String raw;
        /** 假中心这次回了什么状态码；还没回是 0。 */
        volatile int replied;

        private Request(String method, String path, String text) {
            this.method = method;
            this.path = path;
            this.raw = text;
            Map<String, Object> parsed = null;
            if (!text.isEmpty()) {
                try {
                    parsed = Json.asObject(Json.parse(text));
                } catch (RuntimeException ignored) {
                    // 不是 JSON 对象：body 留空
                }
            }
            this.body = parsed == null ? new LinkedHashMap<String, Object>() : parsed;
        }

        String header(String name) {
            for (Map.Entry<String, List<String>> e : headers.entrySet()) {
                if (e.getKey().equalsIgnoreCase(name) && !e.getValue().isEmpty()) {
                    return e.getValue().get(0);
                }
            }
            return null;
        }

        @Override
        public String toString() {
            return method + " " + path + " " + raw;
        }
    }

    /** 一个接口怎么回。 */
    interface Responder {
        Response reply(Request request);
    }

    static final class Response {
        static final Response OK = new Response(200, null, "ok");
        final int status;
        final Object data;
        final String msg;

        Response(int status, Object data, String msg) {
            this.status = status;
            this.data = data;
            this.msg = msg;
        }

        static Response ok(Object data) {
            return new Response(200, data, "ok");
        }

        static Response fail(int status) {
            return new Response(status, null, "假中心故意回 " + status);
        }
    }

    private final HttpServer server;
    private final List<Request> requests = new CopyOnWriteArrayList<>();
    private final Map<String, Responder> responders = new ConcurrentHashMap<>();
    /** 心跳应答里要求的间隔秒数。 */
    volatile int heartbeatSec = 30;

    FakeCenter() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        ExecutorService pool = Executors.newCachedThreadPool(r -> {
            Thread t = new Thread(r, "fake-center");
            t.setDaemon(true);
            return t;
        });
        server.setExecutor(pool);
        server.createContext("/", this::handle);
        server.start();
    }

    String baseUrl() {
        return "http://127.0.0.1:" + server.getAddress().getPort();
    }

    void close() {
        server.stop(0);
    }

    /** 路径以 suffix 结尾的请求交给 responder 回（后设的优先）。 */
    void on(String pathSuffix, Responder responder) {
        responders.put(pathSuffix, responder);
    }

    List<Request> requestsTo(String pathSuffix) {
        List<Request> out = new ArrayList<>();
        for (Request r : requests) {
            if (r.path.endsWith(pathSuffix)) {
                out.add(r);
            }
        }
        return out;
    }

    int count(String pathSuffix) {
        return requestsTo(pathSuffix).size();
    }

    void clear() {
        requests.clear();
    }

    /** 某次执行的 report 请求（包括被拒的那些），按先后排。 */
    List<Map<String, Object>> reports(String runId) {
        List<Map<String, Object>> out = new ArrayList<>();
        for (Request r : requestsTo("/executor/runs/" + runId + "/report")) {
            if (!r.body.isEmpty()) {
                out.add(r.body);
            }
        }
        return out;
    }

    /** 某次执行被中心收下的 report。 */
    List<Map<String, Object>> successfulReports(String runId) {
        List<Map<String, Object>> out = new ArrayList<>();
        for (Request r : requestsTo("/executor/runs/" + runId + "/report")) {
            if (r.replied == 200 && !r.body.isEmpty()) {
                out.add(r.body);
            }
        }
        return out;
    }

    /** 某次执行单独推上来的日志行（不含随结果一起报的）。 */
    List<Map<String, Object>> pushedLines(String runId) {
        List<Map<String, Object>> out = new ArrayList<>();
        for (Request r : requestsTo("/executor/runs/" + runId + "/logs")) {
            out.addAll(linesOf(r.body, "lines"));
        }
        return out;
    }

    /** 某次执行中心一共收到的日志行：单独推的 + 随结果报的。 */
    List<Map<String, Object>> allLines(String runId) {
        List<Map<String, Object>> out = pushedLines(runId);
        for (Map<String, Object> report : reports(runId)) {
            out.addAll(linesOf(report, "logs"));
        }
        return out;
    }

    /** 报结果时随正文带上的日志（键是 logs）。 */
    static List<Map<String, Object>> linesOf(Map<String, Object> body) {
        return linesOf(body, "logs");
    }

    /** 单独推日志的请求键是 lines，随结果报的键是 logs。 */
    static List<Map<String, Object>> linesOf(Map<String, Object> body, String key) {
        Object logs = body.get(key);
        if (logs == null) {
            return Collections.emptyList();
        }
        List<Map<String, Object>> out = new ArrayList<>();
        for (Object item : Json.asArray(logs)) {
            out.add(Json.asObject(item));
        }
        return out;
    }

    static List<String> messages(List<Map<String, Object>> lines) {
        List<String> out = new ArrayList<>();
        for (Map<String, Object> line : lines) {
            out.add(String.valueOf(line.get("message")));
        }
        return out;
    }

    // ------------------------------------------------------------------ 等待

    /** 等路径以 suffix 结尾的请求到了 n 个，返回第 n 个；超时判失败。 */
    Request await(String pathSuffix, int n, long timeoutMillis) throws InterruptedException {
        long deadline = System.currentTimeMillis() + timeoutMillis;
        while (System.currentTimeMillis() < deadline) {
            List<Request> found = requestsTo(pathSuffix);
            if (found.size() >= n) {
                return found.get(n - 1);
            }
            Thread.sleep(10);
        }
        throw new AssertionError("等了 " + timeoutMillis + "ms，" + pathSuffix + " 只收到 " + count(pathSuffix)
                + " 个请求（想要 " + n + " 个）");
    }

    /** 等条件成立；超时判失败。 */
    static void until(String what, long timeoutMillis, BooleanSupplier condition) throws InterruptedException {
        awaitValue(what, timeoutMillis, () -> condition.getAsBoolean() ? Boolean.TRUE : null);
    }

    /** 反复查 probe，拿到非 null 就返回；超时判失败。 */
    static <T> T awaitValue(String what, long timeoutMillis, Supplier<T> probe) throws InterruptedException {
        long deadline = System.currentTimeMillis() + timeoutMillis;
        do {
            T v = probe.get();
            if (v != null) {
                return v;
            }
            Thread.sleep(10);
        } while (System.currentTimeMillis() < deadline);
        throw new AssertionError("等了 " + timeoutMillis + "ms：" + what);
    }

    // ------------------------------------------------------------------ 内部

    private void handle(HttpExchange ex) throws IOException {
        String text;
        try (InputStream in = ex.getRequestBody()) {
            text = Http.read(in);
        }
        Request req = new Request(ex.getRequestMethod(), ex.getRequestURI().getPath(), text);
        for (Map.Entry<String, List<String>> h : ex.getRequestHeaders().entrySet()) {
            req.headers.put(h.getKey(), new ArrayList<>(h.getValue()));
        }
        requests.add(req);
        Response response;
        try {
            response = respond(req);
        } catch (RuntimeException e) {
            response = Response.fail(500);
        }
        req.replied = response.status;
        Map<String, Object> envelope = new LinkedHashMap<>();
        envelope.put("code", (long) response.status);
        envelope.put("msg", response.msg);
        if (response.data != null) {
            envelope.put("data", response.data);
        }
        byte[] out = Json.write(envelope).getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", "application/json; charset=utf-8");
        ex.sendResponseHeaders(response.status, out.length == 0 ? -1 : out.length);
        try (OutputStream os = ex.getResponseBody()) {
            os.write(out);
        }
    }

    private Response respond(Request req) {
        for (Map.Entry<String, Responder> e : responders.entrySet()) {
            if (req.path.endsWith(e.getKey())) {
                return e.getValue().reply(req);
            }
        }
        if (req.path.endsWith(HEARTBEAT)) {
            return Response.ok(Collections.singletonMap("heartbeatSec", (long) heartbeatSec));
        }
        return Response.OK;
    }
}
