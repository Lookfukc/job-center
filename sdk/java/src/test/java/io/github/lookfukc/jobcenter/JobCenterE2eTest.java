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
 * 端到端测试：真实的 Spring Boot 程序 + 真实的调度中心（仓库根目录编译出的二进制）。
 * 默认不运行，{@code mvn -Pe2e verify} 或 {@code make java-e2e} 时才运行。
 *
 * <p>调度中心二进制的位置按顺序查找：系统属性 jobcenter.bin、环境变量 JOB_CENTER_BIN、仓库的 bin/job-center[.exe]。
 *
 * <p>两个用例各自管理自己的程序，执行顺序无关（Boot 2.1 附带的 JUnit 5.3 不支持指定执行顺序，因此不依赖顺序）。
 */
@Tag("e2e")
class JobCenterE2eTest {
    private static final String APP = "e2e-app";
    /** 「关闭程序」用例单独启动的应用，使用另一个应用名。 */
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
        assertTrue(adminToken != null && !"null".equals(adminToken), "登录未返回 access_token：" + login);
        app = startApp(APP, "e2e-inst");
    }

    /**
     * 启动一个真实的 Spring Boot 程序（不带 web，任务位于一个通过 @Import 引入的 bean 上）。
     * 中心同样在本机：执行器只监听回环地址，上报给中心的也是回环地址（先用随机端口获取实际端口）。
     */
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
                        // 应用在中心的设置：随心跳上报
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
        // 执行器上报首次心跳时携带任务清单；该应用启用了自动注册，中心据此自动注册这些任务。
        Map<String, Map<String, Object>> jobs = awaitJobs(APP, 4);
        assertEquals("*/5 * * * * *", jobs.get("hello").get("cron"), "中心记录的定时表达式");
        assertEquals("问好", jobs.get("hello").get("title"));
        assertEquals("世界", jobs.get("hello").get("param"));

        // 中心看到的执行器实例。
        List<Object> instances = Json.asArray(call("GET", "/api/v1/instances?app=" + APP, null));
        assertEquals(1, instances.size(), "中心看到的实例：" + instances);
        Map<String, Object> inst = Json.asObject(instances.get(0));
        assertEquals("e2e-inst", inst.get("name"));
        assertEquals("e2e", inst.get("version"));
        assertEquals(Boolean.TRUE, inst.get("live"));
        assertEquals(4L, num(inst, "jobs"), "实例上报的任务数：" + inst);

        // 心跳携带的应用设置，中心记录在该应用名下。
        Map<String, Object> app = null;
        for (Object item : list(call("GET", "/api/v1/apps", null))) {
            Map<String, Object> row = Json.asObject(item);
            if (APP.equals(row.get("app"))) {
                app = row;
            }
        }
        assertTrue(app != null, "应用列表中没有 " + APP);
        assertEquals(Boolean.TRUE, app.get("autoCreate"), String.valueOf(app));
        assertEquals("Asia/Shanghai", app.get("timezone"), String.valueOf(app));
        assertEquals(7L, num(app, "retentionDays"), String.valueOf(app));

        // 手动执行：验证参数、返回值、日志。
        String runId = trigger(jobs, "hello", "中心");
        Map<String, Object> run = waitRun(runId, WAIT);
        assertEquals("success", run.get("status"), String.valueOf(run));
        assertEquals("你好，中心", run.get("result"));
        assertEquals("manual", run.get("trigger"));
        assertEquals(0L, num(run, "attempt"), "首次执行 attempt 为 0");
        List<String> lines = logLines(runId);
        assertTrue(containsLine(lines, "开始问好") && containsLine(lines, "中心"), "中心存储的日志：" + lines);
        assertEquals("世界", awaitJobs(APP, 4).get("hello").get("param"), "仅对单次执行生效的参数不应修改任务的参数");

        // 失败：错误信息返回中心，任务输出的日志也一并上报。
        runId = trigger(jobs, "boom", "");
        run = waitRun(runId, WAIT);
        assertEquals("failed", run.get("status"), String.valueOf(run));
        assertTrue(String.valueOf(run.get("error")).contains("故意失败"), String.valueOf(run));
        assertTrue(num(run, "logLines") >= 1, "失败的执行中心存储了 " + num(run, "logLines") + " 行日志");
        assertTrue(containsLine(logLines(runId), "马上失败"), "任务输出的「马上失败」应出现在日志中");

        // 定时触发：hello 每 5 秒一次，使用任务自身的参数。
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
        assertEquals("你好，世界", cronRun.get("result"), "定时执行使用的参数不正确");

        // 手动终止：中心更新状态，通知执行器，任务线程被中断。
        CountDownLatch hangStarted = new CountDownLatch(1);
        CountDownLatch hangStopped = new CountDownLatch(1);
        E2eJobs.hangStarted = hangStarted;
        E2eJobs.hangStopped = hangStopped;
        runId = trigger(jobs, "hang", "");
        assertTrue(hangStarted.await(WAIT, TimeUnit.MILLISECONDS), "hang 应已开始执行");
        run = obj(call("GET", "/api/v1/runs/" + runId, null));
        assertEquals("running", run.get("status"), "hang 应处于执行中：" + run);
        Map<String, Object> killed = obj(call("POST", "/api/v1/runs/" + runId + "/kill", mapOf("reason", "不需要了")));
        assertEquals("killed", killed.get("status"), String.valueOf(killed));
        assertTrue(String.valueOf(killed.get("error")).contains("不需要了"), String.valueOf(killed));
        assertTrue(hangStopped.await(WAIT, TimeUnit.MILLISECONDS), "终止后任务线程应被中断");

        // 超时：slow 限时 2 秒。执行器到期后自行取消并上报失败；中心保留 30 秒宽限才处理，因此此处应为 failed。
        runId = trigger(jobs, "slow", "");
        run = waitRun(runId, WAIT);
        assertEquals("failed", run.get("status"), String.valueOf(run));
        assertTrue(String.valueOf(run.get("error")).contains("超时"), String.valueOf(run));

        // 再次终止已结束的执行：返回当前状态，不报错。
        Map<String, Object> again = obj(call("POST", "/api/v1/runs/" + runId + "/kill", mapOf()));
        assertEquals(run.get("status"), again.get("status"), String.valueOf(again));
    }

    /** Crons 中的常量和方法生成的定时表达式，中心均应接受：每项都在中心实际创建一个任务，验证能否计算出下一次触发时间。 */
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
            assertEquals(e.getValue(), job.get("cron"), "中心记录的 " + e.getKey() + " 的定时表达式");
            assertTrue(String.valueOf(job.get("nextTrigger")).startsWith("20"), e.getKey() + " 未计算出下一次触发时间：" + job);
        }
    }

    /** 关闭 Spring Boot 程序：执行器随之停止，运行中的任务按取消上报给中心。本用例单独启动一个程序（另一个应用名），关闭的也是该程序。 */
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
            assertTrue(hangStarted.await(WAIT, TimeUnit.MILLISECONDS), "hang 应已开始执行");

            long t0 = System.nanoTime();
            closing.close();
            long waitedMs = (System.nanoTime() - t0) / 1_000_000;
            assertTrue(waitedMs < 15_000, "关闭最多等待 shutdown-timeout（5 秒），实际 " + waitedMs + "ms");
            assertTrue(hangStopped.await(WAIT, TimeUnit.MILLISECONDS), "任务线程应被中断");

            Map<String, Object> run = waitRun(runId, WAIT);
            assertEquals("failed", run.get("status"), "被取消的任务按失败上报：" + run);
            assertEquals("任务被取消", run.get("error"), String.valueOf(run));
        } finally {
            // 重复关闭无副作用；中途断言失败时也不遗留进程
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

    /** 任务均定义在该 bean 上。 */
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

        /** 一直阻塞直到被终止：被中断时记录标记。 */
        @JobCenterJob(name = "hang", timeoutSec = 120)
        public String hang() throws InterruptedException {
            hangStarted.countDown();
            try {
                Thread.sleep(120_000);
                return "不应执行到此";
            } catch (InterruptedException e) {
                hangStopped.countDown();
                throw e;
            }
        }

        /** 限时 2 秒，但休眠 30 秒：按超时结束。 */
        @JobCenterJob(name = "slow", timeoutSec = 2)
        public String slow() throws InterruptedException {
            Thread.sleep(30_000);
            return "不应执行到此";
        }
    }

    // ------------------------------------------------------------------ 调度中心

    /** 编译好的调度中心二进制；找不到时跳过。 */
    private static Path centerBinary() {
        String fromProperty = System.getProperty("jobcenter.bin");
        String fromEnv = System.getenv("JOB_CENTER_BIN");
        String configured = fromProperty != null && !fromProperty.isEmpty() ? fromProperty : fromEnv;
        if (configured != null && !configured.isEmpty()) {
            return Paths.get(configured);
        }
        String exe = System.getProperty("os.name", "").toLowerCase().contains("win") ? ".exe" : "";
        // 测试的工作目录是 sdk/java，仓库根目录在上两层
        return Paths.get("..", "..", "bin", "job-center" + exe).toAbsolutePath().normalize();
    }

    private static void startCenter() throws Exception {
        Path bin = centerBinary();
        Assumptions.assumeTrue(Files.isRegularFile(bin), "找不到调度中心二进制 " + bin + "：先在仓库根目录 make build（或 -Djobcenter.bin=…）");
        File dataDir = Files.createTempDirectory("job-center-e2e-").toFile();
        dataDir.deleteOnExit();
        String addr = "127.0.0.1:" + freePort();
        centerBase = "http://" + addr;
        // 为中心写入临时配置文件：自动注册、时区等设置跟随应用，在上方执行器配置中给出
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
                // 进程已退出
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
                // 尚未启动
            }
            if (System.currentTimeMillis() > deadline) {
                fail("调度中心 " + WAIT + "ms 内未就绪，输出：\n" + tailOfCenterOutput());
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

    /** 发送一个请求，返回应答中的 data（已解析为 map / 列表 / 数字 / 字符串）；HTTP 状态或业务码不符时直接判定失败。 */
    private static Object call(String method, String path, Map<String, Object> body) throws IOException {
        // POST 一律携带正文：不带正文的 POST，HttpURLConnection 会自动改为 GET
        String json = body == null ? null : Json.write(body);
        String[] r = Http.call(method, centerBase + path, json, "Authorization", "Bearer " + adminToken);
        Map<String, Object> env = Json.asObject(Json.parse(r[1]));
        assertEquals(200L, num(env, "code"), method + " " + path + "：HTTP " + r[0] + "，" + r[1]);
        assertEquals("200", r[0], method + " " + path + "：" + r[1]);
        return env.get("data");
    }

    /** 某应用的任务，按任务名索引；等待数量达到 n 个为止。 */
    private static Map<String, Map<String, Object>> awaitJobs(String appName, int n) throws Exception {
        long deadline = System.currentTimeMillis() + WAIT;
        Map<String, Map<String, Object>> jobs = jobMap(appName);
        while (jobs.size() < n && System.currentTimeMillis() < deadline) {
            Thread.sleep(200);
            jobs = jobMap(appName);
        }
        assertEquals(n, jobs.size(), appName + " 在中心注册的任务：" + jobs.keySet());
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

    /** 相当于在控制台手动执行一次任务，返回执行 id。 */
    private static String trigger(Map<String, Map<String, Object>> jobs, String name, String param) throws IOException {
        Map<String, Object> body = param.isEmpty() ? mapOf() : mapOf("param", param);
        Map<String, Object> run = obj(call("POST", "/api/v1/jobs/" + jobs.get(name).get("id") + "/run", body));
        assertEquals(true, "running".equals(run.get("status")) || "queued".equals(run.get("status")),
                "执行 " + name + " 创建后的状态为 " + run.get("status"));
        return String.valueOf(run.get("id"));
    }

    /** 等待一次执行结束，返回最终记录。 */
    private static Map<String, Object> waitRun(String runId, long limit) throws Exception {
        long deadline = System.currentTimeMillis() + limit;
        Map<String, Object> run = obj(call("GET", "/api/v1/runs/" + runId, null));
        while (("running".equals(run.get("status")) || "queued".equals(run.get("status")))
                && System.currentTimeMillis() < deadline) {
            Thread.sleep(100);
            run = obj(call("GET", "/api/v1/runs/" + runId, null));
        }
        assertTrue(!"running".equals(run.get("status")) && !"queued".equals(run.get("status")),
                "等待 " + limit + "ms 后，执行 " + runId + " 仍为 " + run.get("status"));
        return run;
    }

    /** 中心存储的某次执行的日志行。 */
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
        assertNotNull(v, "应答中没有 data");
        return Json.asObject(v);
    }

    private static List<Object> list(Object v) {
        assertNotNull(v, "应答中没有 data");
        Object items = v instanceof Map ? ((Map<?, ?>) v).get("items") : v;
        return items == null ? new ArrayList<>() : Json.asArray(items);
    }

    private static long num(Map<String, Object> m, String key) {
        Object v = m.get(key);
        assertTrue(v instanceof Number, key + " 不是数字：" + v);
        return ((Number) v).longValue();
    }
}
