package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.springframework.boot.SpringBootConfiguration;
import org.springframework.boot.autoconfigure.EnableAutoConfiguration;
import org.springframework.boot.builder.SpringApplicationBuilder;
import org.springframework.context.ConfigurableApplicationContext;
import org.springframework.context.annotation.Import;

import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.net.ServerSocket;
import java.time.DayOfWeek;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

/**
 * 端到端：真的 Spring Boot 程序 + 真的调度中心（仓库根目录编译出来的那个二进制）。
 * 默认不跑，{@code mvn -Pe2e verify} 或 {@code make java-e2e} 才跑。
 *
 * <p>调度中心二进制的位置按顺序找：系统属性 jobcenter.bin、环境变量 JOB_CENTER_BIN、仓库的 bin/job-center[.exe]。
 *
 * <p>两个用例各管各的程序，谁先跑都行（Boot 2.1 带的 JUnit 5.3 没有指定执行顺序的写法，所以不依赖顺序）。
 */
@Tag("e2e")
class JobCenterE2eTest {
    private static final String APP = "e2e-app";
    /** 「关程序」那个用例自己起的应用，用的是另一个应用名。 */
    private static final String CLOSING_APP = "e2e-app-shutdown";
    private static final String ADMIN = "admin";
    private static final String PASSWORD = "e2e-password-0001";
    private static final String TOKEN = "e2e-executor-token-0001";
    private static final long WAIT = 30_000;

    private static Process centerProcess;
    private static String centerBase;
    private static final StringBuilder centerOutput = new StringBuilder();
    private static String adminToken;
    private static ConfigurableApplicationContext app;

    @BeforeAll
    static void startCenterAndApp() throws Exception {
        startCenter();
        Map<String, Object> login = obj(call("POST", "/api/v1/auth/login",
                mapOf("userName", ADMIN, "password", PASSWORD)));
        adminToken = String.valueOf(login.get("access_token"));
        assertTrue(adminToken != null && !"null".equals(adminToken), "登录没返回 access_token：" + login);
        app = startApp(APP, "e2e-inst");
    }

    /** 起一个真的 Spring Boot 程序（不带 web，任务在一个被 @Import 进来的 bean 上）。
     *  中心也在本机：执行器只听回环地址，报给中心的也是回环地址（先用随机端口探出实际端口）。 */
    private static ConfigurableApplicationContext startApp(String appName, String instanceName) throws IOException {
        int port = freePort();
        return new SpringApplicationBuilder(E2eApp.class)
                .properties("spring.application.name=" + appName,
                        "job-center.server=" + centerBase,
                        "job-center.token=" + TOKEN,
                        "job-center.bind=127.0.0.1",
                        "job-center.port=" + port,
                        "job-center.advertise=127.0.0.1:" + port,
                        "job-center.instance-name=" + instanceName,
                        "job-center.version=e2e",
                        "job-center.shutdown-timeout=5s",
                        // 这个应用在中心那边的设置：随心跳报上去
                        "job-center.auto-create=true",
                        "job-center.timezone=Asia/Shanghai",
                        "job-center.retention-days=7",
                        "logging.level.root=INFO")
                .run();
    }

    @AfterAll
    static void stopEverything() {
        if (app != null) {
            app.close();
        }
        if (centerProcess != null) {
            centerProcess.destroy();
            try {
                if (!centerProcess.waitFor(5, TimeUnit.SECONDS)) {
                    centerProcess.destroyForcibly();
                    centerProcess.waitFor(5, TimeUnit.SECONDS);
                }
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }
    }

    // ------------------------------------------------------------------ 测试

    @Test
    void starterAgainstTheRealCenter() throws Exception {
        // 执行器报第一次心跳时任务清单跟着上去；这个应用开了自动建档，中心就给它们建了档。
        Map<String, Map<String, Object>> jobs = awaitJobs(APP, 4);
        assertEquals("*/5 * * * * *", jobs.get("hello").get("cron"), "中心记下的定时表达式");
        assertEquals("问好", jobs.get("hello").get("title"));
        assertEquals("世界", jobs.get("hello").get("param"));

        // 中心看到的执行器实例。
        List<Object> instances = Json.asArray(call("GET", "/api/v1/instances?app=" + APP, null));
        assertEquals(1, instances.size(), "中心看到的实例：" + instances);
        Map<String, Object> inst = Json.asObject(instances.get(0));
        assertEquals("e2e-inst", inst.get("name"));
        assertEquals("e2e", inst.get("version"));
        assertEquals(Boolean.TRUE, inst.get("live"));
        assertEquals(4L, num(inst, "jobs"), "实例报的任务数：" + inst);

        // 心跳带上去的应用设置，中心记在了这个应用名下。
        Map<String, Object> app = null;
        for (Object item : list(call("GET", "/api/v1/apps", null))) {
            Map<String, Object> row = Json.asObject(item);
            if (APP.equals(row.get("app"))) {
                app = row;
            }
        }
        assertTrue(app != null, "应用一览里没有 " + APP);
        assertEquals(Boolean.TRUE, app.get("autoCreate"), String.valueOf(app));
        assertEquals("Asia/Shanghai", app.get("timezone"), String.valueOf(app));
        assertEquals(7L, num(app, "retentionDays"), String.valueOf(app));

        // 手动执行：参数、返回值、日志都走一遍。
        String runId = trigger(jobs, "hello", "中心");
        Map<String, Object> run = waitRun(runId, WAIT);
        assertEquals("success", run.get("status"), String.valueOf(run));
        assertEquals("你好，中心", run.get("result"));
        assertEquals("manual", run.get("trigger"));
        assertEquals(0L, num(run, "attempt"), "第一次执行 attempt 是 0");
        List<String> lines = logLines(runId);
        assertTrue(containsLine(lines, "开始问好") && containsLine(lines, "中心"), "中心存的日志：" + lines);
        assertEquals("世界", awaitJobs(APP, 4).get("hello").get("param"), "只对一次执行生效的参数不该改掉任务的参数");

        // 失败：错误原样带回中心，任务写的日志也带回去。
        runId = trigger(jobs, "boom", "");
        run = waitRun(runId, WAIT);
        assertEquals("failed", run.get("status"), String.valueOf(run));
        assertTrue(String.valueOf(run.get("error")).contains("故意失败"), String.valueOf(run));
        assertTrue(num(run, "logLines") >= 1, "失败的那次执行中心存了 " + num(run, "logLines") + " 行日志");
        assertTrue(containsLine(logLines(runId), "马上失败"), "任务写的「马上失败」应该在日志里");

        // 定时触发：hello 每 5 秒一次，走的是任务自己的参数。
        final long deadline = System.currentTimeMillis() + WAIT;
        Map<String, Object> cronRun = null;
        while (cronRun == null && System.currentTimeMillis() < deadline) {
            for (Object item : list(call("GET", "/api/v1/runs?app=" + APP + "&jobName=hello&pageSize=200", null))) {
                Map<String, Object> r = Json.asObject(item);
                if ("cron".equals(r.get("trigger")) && "success".equals(r.get("status"))) {
                    cronRun = r;
                }
            }
            if (cronRun == null) {
                Thread.sleep(200);
            }
        }
        assertNotNull(cronRun, WAIT + "ms 内没有定时触发成功的 hello");
        assertEquals("你好，世界", cronRun.get("result"), "定时执行用的参数不对");

        // 人工终止：中心改状态，通知执行器，任务线程被中断。
        CountDownLatch hangStarted = new CountDownLatch(1);
        CountDownLatch hangStopped = new CountDownLatch(1);
        E2eJobs.hangStarted = hangStarted;
        E2eJobs.hangStopped = hangStopped;
        runId = trigger(jobs, "hang", "");
        assertTrue(hangStarted.await(WAIT, TimeUnit.MILLISECONDS), "hang 应该开始执行");
        run = obj(call("GET", "/api/v1/runs/" + runId, null));
        assertEquals("running", run.get("status"), "hang 应该正在执行：" + run);
        Map<String, Object> killed = obj(call("POST", "/api/v1/runs/" + runId + "/kill", mapOf("reason", "不需要了")));
        assertEquals("killed", killed.get("status"), String.valueOf(killed));
        assertTrue(String.valueOf(killed.get("error")).contains("不需要了"), String.valueOf(killed));
        assertTrue(hangStopped.await(WAIT, TimeUnit.MILLISECONDS), "终止之后任务线程应该被中断");

        // 超时：slow 限 2 秒。执行器到点自己取消、报失败；中心留 30 秒宽限才动手，所以这里应该是 failed。
        runId = trigger(jobs, "slow", "");
        run = waitRun(runId, WAIT);
        assertEquals("failed", run.get("status"), String.valueOf(run));
        assertTrue(String.valueOf(run.get("error")).contains("超时"), String.valueOf(run));

        // 再终止一次已经结束的执行：原样返回，不报错。
        Map<String, Object> again = obj(call("POST", "/api/v1/runs/" + runId + "/kill", mapOf()));
        assertEquals(run.get("status"), again.get("status"), String.valueOf(again));
    }

    /** Crons 里的常量和方法生成的时间表，中心都要认：每个都真的在中心上建一个任务，看算不算得出下一次触发时间。 */
    @Test
    void cronHelpersAreAcceptedByTheCenter() throws Exception {
        Map<String, String> specs = new LinkedHashMap<>();
        specs.put("hourly", Crons.HOURLY);
        specs.put("daily", Crons.DAILY);
        specs.put("weekly", Crons.WEEKLY);
        specs.put("monthly", Crons.MONTHLY);
        specs.put("yearly", Crons.YEARLY);
        specs.put("every-10m", Crons.every(10, TimeUnit.MINUTES));
        specs.put("at-half", Crons.hourly(30));
        specs.put("at-3", Crons.daily(3, 0));
        specs.put("friday-evening", Crons.weekly(DayOfWeek.FRIDAY, 18, 0));
        specs.put("first-day", Crons.monthly(1, 9, 30));
        for (Map.Entry<String, String> e : specs.entrySet()) {
            Map<String, Object> job = obj(call("POST", "/api/v1/jobs", mapOf("app", "cron-check", "name", e.getKey(), "cron", e.getValue())));
            assertEquals(e.getValue(), job.get("cron"), "中心记下的 " + e.getKey() + " 的时间表");
            assertTrue(String.valueOf(job.get("nextTrigger")).startsWith("20"), e.getKey() + " 没有算出下一次触发时间：" + job);
        }
    }

    /** 关掉 Spring Boot 程序：执行器跟着停，正在跑的任务按取消报给中心。这个用例自己起一个程序（另一个应用名），关的也是它。 */
    @Test
    void closingTheAppStopsTheExecutorAndCancelsRunningJobs() throws Exception {
        ConfigurableApplicationContext closing = startApp(CLOSING_APP, "e2e-closing");
        try {
            Map<String, Map<String, Object>> jobs = awaitJobs(CLOSING_APP, 4);
            CountDownLatch hangStarted = new CountDownLatch(1);
            CountDownLatch hangStopped = new CountDownLatch(1);
            E2eJobs.hangStarted = hangStarted;
            E2eJobs.hangStopped = hangStopped;
            String runId = trigger(jobs, "hang", "");
            assertTrue(hangStarted.await(WAIT, TimeUnit.MILLISECONDS), "hang 应该开始执行");

            long t0 = System.nanoTime();
            closing.close();
            long waitedMs = (System.nanoTime() - t0) / 1_000_000;
            assertTrue(waitedMs < 15_000, "关闭最多等 shutdown-timeout（5 秒），实际 " + waitedMs + "ms");
            assertTrue(hangStopped.await(WAIT, TimeUnit.MILLISECONDS), "任务线程应该被中断");

            Map<String, Object> run = waitRun(runId, WAIT);
            assertEquals("failed", run.get("status"), "被取消的任务按失败报：" + run);
            assertEquals("任务被取消", run.get("error"), String.valueOf(run));
        } finally {
            // 关过再关一次没事；中间断言失败时也不把它留着
            closing.close();
        }
    }

    // ------------------------------------------------------------------ 应用

    /** 只有一个 bean 的 Spring Boot 程序。 */
    @SpringBootConfiguration
    @EnableAutoConfiguration
    @Import(JobCenterE2eTest.E2eJobs.class)
    static class E2eApp {
    }

    /** 任务都写在这个 bean 上。 */
    public static class E2eJobs {
        static volatile CountDownLatch hangStarted = new CountDownLatch(1);
        static volatile CountDownLatch hangStopped = new CountDownLatch(1);

        @JobCenterJob(name = "hello", title = "问好", cron = "*/5 * * * * *", param = "世界")
        public String hello(JobContext ctx) {
            ctx.logger().info("开始问好", "参数", ctx.param());
            return "你好，" + ctx.param();
        }

        @JobCenterJob(name = "boom")
        public String boom(JobContext ctx) {
            ctx.logger().warn("马上失败");
            throw new IllegalStateException("故意失败");
        }

        /** 一直挂着，直到被终止：被中断时记一笔。 */
        @JobCenterJob(name = "hang", timeoutSec = 120)
        public String hang() throws InterruptedException {
            hangStarted.countDown();
            try {
                Thread.sleep(120_000);
                return "不该跑到这";
            } catch (InterruptedException e) {
                hangStopped.countDown();
                throw e;
            }
        }

        /** 限 2 秒，但要睡 30 秒：按超时结束。 */
        @JobCenterJob(name = "slow", timeoutSec = 2)
        public String slow() throws InterruptedException {
            Thread.sleep(30_000);
            return "不该跑到这";
        }
    }

    // ------------------------------------------------------------------ 调度中心

    /** 编译好的调度中心二进制；找不到就跳过。 */
    private static Path centerBinary() {
        String fromProperty = System.getProperty("jobcenter.bin");
        String fromEnv = System.getenv("JOB_CENTER_BIN");
        String configured = fromProperty != null && !fromProperty.isEmpty() ? fromProperty : fromEnv;
        if (configured != null && !configured.isEmpty()) {
            return Paths.get(configured);
        }
        String exe = System.getProperty("os.name", "").toLowerCase().contains("win") ? ".exe" : "";
        // 测试的工作目录是 sdk/java，仓库根在上面两层
        return Paths.get("..", "..", "bin", "job-center" + exe).toAbsolutePath().normalize();
    }

    private static void startCenter() throws Exception {
        Path bin = centerBinary();
        Assumptions.assumeTrue(Files.isRegularFile(bin), "找不到调度中心二进制 " + bin + "：先在仓库根目录 make build（或 -Djobcenter.bin=…）");
        File dataDir = Files.createTempDirectory("job-center-e2e-").toFile();
        dataDir.deleteOnExit();
        String addr = "127.0.0.1:" + freePort();
        centerBase = "http://" + addr;
        // 给中心写一份临时的配置文件：自动建档、时区这些是跟着应用走的，在上面执行器的配置里给
        Path configFile = dataDir.toPath().resolve("config.yaml");
        Files.write(configFile, String.join("\n",
                "address: \"" + addr + "\"",
                "database: \"sqlite://" + dataDir.getAbsolutePath().replace('\\', '/') + "/job-center.db\"",
                "admin_user: \"" + ADMIN + "\"",
                "admin_password: \"" + PASSWORD + "\"",
                "executor_token: \"" + TOKEN + "\"",
                "").getBytes(StandardCharsets.UTF_8));
        ProcessBuilder pb = new ProcessBuilder(bin.toString(), "-c", configFile.toString())
                .redirectErrorStream(true);
        centerProcess = pb.start();

        Thread drain = new Thread(() -> {
            try (BufferedReader r = new BufferedReader(new InputStreamReader(centerProcess.getInputStream(), StandardCharsets.UTF_8))) {
                String line;
                while ((line = r.readLine()) != null) {
                    synchronized (centerOutput) {
                        centerOutput.append(line).append('\n');
                        if (centerOutput.length() > 200_000) {
                            centerOutput.delete(0, centerOutput.length() - 100_000);
                        }
                    }
                }
            } catch (IOException ignored) {
                // 进程退了
            }
        }, "center-output");
        drain.setDaemon(true);
        drain.start();

        long deadline = System.currentTimeMillis() + WAIT;
        while (true) {
            try {
                String[] r = Http.call("GET", centerBase + "/healthz", null);
                if ("200".equals(r[0])) {
                    return;
                }
            } catch (IOException notUpYet) {
                // 还没起来
            }
            if (System.currentTimeMillis() > deadline) {
                fail("调度中心 " + WAIT + "ms 内没有就绪，输出：\n" + tailOfCenterOutput());
            }
            Thread.sleep(100);
        }
    }

    private static String tailOfCenterOutput() {
        synchronized (centerOutput) {
            String s = centerOutput.toString();
            return s.length() > 8000 ? "…（前面省略）…\n" + s.substring(s.length() - 8000) : s;
        }
    }

    private static int freePort() throws IOException {
        try (ServerSocket s = new ServerSocket(0)) {
            return s.getLocalPort();
        }
    }

    // ------------------------------------------------------------------ 管理接口

    /** 发一个请求，返回应答里的 data（已经解成 map / 列表 / 数字 / 字符串）；HTTP 状态或业务码不对就直接判失败。 */
    private static Object call(String method, String path, Map<String, Object> body) throws IOException {
        // POST 一律带正文：不带正文的 POST，HttpURLConnection 会偷偷改成 GET
        String json = body == null ? null : Json.write(body);
        String[] r = Http.call(method, centerBase + path, json, "Authorization", "Bearer " + adminToken);
        Map<String, Object> env = Json.asObject(Json.parse(r[1]));
        assertEquals(200L, num(env, "code"), method + " " + path + "：HTTP " + r[0] + "，" + r[1]);
        assertEquals("200", r[0], method + " " + path + "：" + r[1]);
        return env.get("data");
    }

    /** 某个应用的任务，按任务名索引；等到有 n 个为止。 */
    private static Map<String, Map<String, Object>> awaitJobs(String appName, int n) throws Exception {
        long deadline = System.currentTimeMillis() + WAIT;
        Map<String, Map<String, Object>> jobs = jobMap(appName);
        while (jobs.size() < n && System.currentTimeMillis() < deadline) {
            Thread.sleep(200);
            jobs = jobMap(appName);
        }
        assertEquals(n, jobs.size(), appName + " 在中心建档的任务：" + jobs.keySet());
        return jobs;
    }

    private static Map<String, Map<String, Object>> jobMap(String appName) throws IOException {
        Map<String, Map<String, Object>> m = new LinkedHashMap<>();
        for (Object item : list(call("GET", "/api/v1/jobs?app=" + appName + "&pageSize=200", null))) {
            Map<String, Object> job = Json.asObject(item);
            if (job.get("name") != null) {
                m.put(String.valueOf(job.get("name")), job);
            }
        }
        return m;
    }

    /** 在页面上点一次「立即执行」，返回执行 id。 */
    private static String trigger(Map<String, Map<String, Object>> jobs, String name, String param) throws IOException {
        Map<String, Object> body = param.isEmpty() ? mapOf() : mapOf("param", param);
        Map<String, Object> run = obj(call("POST", "/api/v1/jobs/" + jobs.get(name).get("id") + "/run", body));
        assertEquals(true, "running".equals(run.get("status")) || "queued".equals(run.get("status")),
                "执行 " + name + " 登记下来的状态是 " + run.get("status"));
        return String.valueOf(run.get("id"));
    }

    /** 等一次执行结束，返回最终的记录。 */
    private static Map<String, Object> waitRun(String runId, long limit) throws Exception {
        long deadline = System.currentTimeMillis() + limit;
        Map<String, Object> run = obj(call("GET", "/api/v1/runs/" + runId, null));
        while (("running".equals(run.get("status")) || "queued".equals(run.get("status")))
                && System.currentTimeMillis() < deadline) {
            Thread.sleep(100);
            run = obj(call("GET", "/api/v1/runs/" + runId, null));
        }
        assertTrue(!"running".equals(run.get("status")) && !"queued".equals(run.get("status")),
                "等了 " + limit + "ms，执行 " + runId + " 还是 " + run.get("status"));
        return run;
    }

    /** 中心存下来的某次执行的日志行。 */
    private static List<String> logLines(String runId) throws IOException {
        List<String> lines = new ArrayList<>();
        Map<String, Object> data = obj(call("GET", "/api/v1/runs/" + runId + "/logs?limit=5000", null));
        for (Object item : Json.asArray(data.get("items"))) {
            lines.add(String.valueOf(Json.asObject(item).get("message")));
        }
        return lines;
    }

    private static boolean containsLine(List<String> lines, String want) {
        for (String line : lines) {
            if (line.contains(want)) {
                return true;
            }
        }
        return false;
    }

    // ------------------------------------------------------------------ 小工具

    private static Map<String, Object> mapOf(Object... kv) {
        Map<String, Object> m = new LinkedHashMap<>();
        for (int i = 0; i + 1 < kv.length; i += 2) {
            m.put(String.valueOf(kv[i]), kv[i + 1]);
        }
        return m;
    }

    private static Map<String, Object> obj(Object v) {
        assertNotNull(v, "应答里没有 data");
        return Json.asObject(v);
    }

    private static List<Object> list(Object v) {
        assertNotNull(v, "应答里没有 data");
        Object items = v instanceof Map ? ((Map<?, ?>) v).get("items") : v;
        return items == null ? new ArrayList<>() : Json.asArray(items);
    }

    private static long num(Map<String, Object> m, String key) {
        Object v = m.get(key);
        assertTrue(v instanceof Number, key + " 不是数字：" + v);
        return ((Number) v).longValue();
    }
}
