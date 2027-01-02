package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

/** 执行器针对模拟调度中心的测试：心跳、下发、日志、结果、终止、超时、重试、关闭。 */
class ExecutorTest {
    private static final String TOKEN = "0123456789abcdef";
    private static final long WAIT = 30_000;

    private FakeCenter center;
    private JobCenterExecutor exe;

    @AfterEach
    void tearDown() {
        if (exe != null) {
            exe.stop();
        }
        if (center != null) {
            center.close();
        }
    }

    // ------------------------------------------------------------------ 辅助方法

    private JobCenterExecutor newExecutor() throws IOException {
        center = new FakeCenter();
        return use(center);
    }

    /** 在已有的模拟中心上创建执行器：随机端口、日志每 300ms 推送、心跳失败后 200ms 重试、关闭最多等待 1 秒。 */
    private JobCenterExecutor use(FakeCenter c) {
        return use(c, JobCenterSettings.builder().server(c.baseUrl()).app("demo").token(TOKEN)
                .bind("127.0.0.1").port(0).instanceName("inst-1").version("v1")
                .shutdownTimeout(Duration.ofSeconds(1)).build());
    }

    /** 同 {@link #use(FakeCenter)}，配置由调用方给出（用于请求体上限这类只能通过配置设置的项）。 */
    private JobCenterExecutor use(FakeCenter c, JobCenterSettings settings) {
        exe = new JobCenterExecutor(settings);
        exe.setFlushInterval(Duration.ofMillis(300));
        exe.setFlushLines(32);
        exe.setRetryHeartbeat(Duration.ofMillis(200));
        return exe;
    }

    private String url(String path) {
        return "http://" + exe.address() + path;
    }

    private String[] call(String method, String path, String body) throws IOException {
        return Http.call(method, url(path), body, JobCenterExecutor.TOKEN_HEADER, TOKEN);
    }

    private static Map<String, Object> runRequest(String runId, String app, String job, String param, long timeoutSec,
            long attempt) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("runId", runId);
        m.put("app", app);
        m.put("jobName", job);
        m.put("param", param);
        m.put("timeoutSec", timeoutSec);
        m.put("attempt", attempt);
        return m;
    }

    /** 中心下发一次执行（应用 demo、不限时、首次），返回 {状态码, 正文}。 */
    private String[] dispatch(String runId, String job) throws IOException {
        return call("POST", "/run", Json.write(runRequest(runId, "demo", job, "", 0, 0)));
    }

    private static Map<String, Object> object(String text) {
        return Json.asObject(Json.parse(text));
    }

    /** 等待某次执行被中心接收的结果并返回。 */
    private Map<String, Object> awaitReport(String runId) throws InterruptedException {
        return FakeCenter.awaitValue("结果 " + runId, WAIT,
                () -> center.successfulReports(runId).isEmpty() ? null : center.successfulReports(runId).get(0));
    }

    private Map<String, Object> status(String runId) throws IOException {
        String[] r = call("GET", "/run/" + runId + "/status", null);
        return object(r[1]);
    }

    private static JobDefinition job(String name, JobDefinition.Handler handler) {
        return JobDefinition.builder().name(name).handler(handler).build();
    }

    // ------------------------------------------------------------------ 心跳

    @Test
    void heartbeatCarriesTheRegistrationAndFollowsTheCentersInterval() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.register(JobDefinition.builder().name("a-first").title("第一个").handler(ctx -> "x").build());
        center.heartbeatSec = 2;
        e.start();

        FakeCenter.Request h = center.await(FakeCenter.HEARTBEAT, 1, WAIT);
        assertEquals(TOKEN, h.header(JobCenterExecutor.TOKEN_HEADER), "心跳携带令牌");
        assertEquals("demo", h.body.get("app"));
        assertEquals(e.address(), h.body.get("address"));
        assertTrue(e.address().startsWith("127.0.0.1:"), e.address());
        assertEquals("inst-1", h.body.get("name"));
        assertEquals("v1", h.body.get("version"));
        assertEquals(1, Json.asArray(h.body.get("jobs")).size());
        Map<String, Object> spec = Json.asObject(Json.asArray(h.body.get("jobs")).get(0));
        assertEquals("a-first", spec.get("name"));
        assertEquals("第一个", spec.get("title"));
        assertEquals("serial", spec.get("blockStrategy"));
        assertEquals("first", spec.get("routeStrategy"));
        // 应用设置随心跳上报；未配置的项不携带
        Map<String, Object> settings = Json.asObject(h.body.get("settings"));
        assertEquals(Boolean.FALSE, settings.get("autoCreate"));
        assertEquals(1, settings.size(), "未配置的项不携带：" + settings);

        FakeCenter.awaitValue("心跳间隔改为中心指定的 2 秒", WAIT,
                () -> e.heartbeatInterval().equals(Duration.ofSeconds(2)) ? Boolean.TRUE : null);

        // 启动后注册的任务，下一次心跳即携带；清单按名称排序
        e.register(job("z-late", ctx -> "late"));
        center.clear();
        FakeCenter.Request next = center.await(FakeCenter.HEARTBEAT, 1, WAIT);
        List<String> names = new ArrayList<>();
        for (Object item : Json.asArray(next.body.get("jobs"))) {
            names.add(String.valueOf(Json.asObject(item).get("name")));
        }
        assertEquals(Arrays.asList("a-first", "z-late"), names);
    }

    @Test
    void theHeartbeatIntervalFallsBackToThirtySecondsWhenTheCenterDoesNotSay() throws Exception {
        JobCenterExecutor e = newExecutor();
        center.heartbeatSec = 0;
        e.start();
        center.await(FakeCenter.HEARTBEAT, 1, WAIT);
        FakeCenter.awaitValue("默认心跳间隔", WAIT,
                () -> e.heartbeatInterval().equals(Duration.ofSeconds(30)) ? Boolean.TRUE : null);
    }

    @Test
    void heartbeatFailuresAreRetriedUntilTheCenterAnswers() throws Exception {
        JobCenterExecutor e = newExecutor();
        AtomicInteger beats = new AtomicInteger();
        center.on(FakeCenter.HEARTBEAT, req -> beats.incrementAndGet() <= 2 ? FakeCenter.Response.fail(503)
                : FakeCenter.Response.OK);
        e.start();
        center.await(FakeCenter.HEARTBEAT, 3, WAIT);
        FakeCenter.awaitValue("心跳恢复后的间隔", WAIT,
                () -> e.heartbeatInterval().equals(Duration.ofSeconds(30)) ? Boolean.TRUE : null);
    }

    @Test
    void theAdvertisedAddressIsWhatTheCenterIsTold() throws Exception {
        center = new FakeCenter();
        exe = new JobCenterExecutor(JobCenterSettings.builder().server(center.baseUrl()).app("demo").token(TOKEN)
                .bind("127.0.0.1").port(0).advertise("executor-1:9700").build());
        exe.start();
        assertEquals("executor-1:9700", exe.address());
        assertEquals("executor-1:9700", center.await(FakeCenter.HEARTBEAT, 1, WAIT).body.get("address"));
    }

    // ------------------------------------------------------------------ 执行任务

    @Test
    void aJobRunsAndItsResultAndLogsReachTheCenter() throws Exception {
        JobCenterExecutor e = newExecutor();
        AtomicReference<String> threadName = new AtomicReference<>();
        AtomicLong deadline = new AtomicLong(-1);
        e.register(job("a-first", ctx -> {
            threadName.set(Thread.currentThread().getName());
            deadline.set(ctx.deadlineMillis());
            ctx.logger().info("开始", "任务", ctx.jobName(), "attempt", ctx.attempt());
            ctx.logger().warn("参数为 " + ctx.param());
            return "done:" + ctx.param() + "@" + ctx.runId();
        }));
        e.start();

        String[] r = call("POST", "/run", Json.write(runRequest("r-ok", "demo", "a-first", "x", 0, 2)));
        assertEquals("200", r[0]);
        assertEquals("{\"accepted\":true}", r[1]);

        Map<String, Object> report = awaitReport("r-ok");
        assertEquals("success", report.get("status"));
        assertEquals("done:x@r-ok", report.get("result"));
        assertFalse(report.containsKey("error"));
        assertTrue(String.valueOf(report.get("startedAt")).length() > 0, "startedAt 为格式化的时间");
        assertTrue(String.valueOf(report.get("finishedAt")).compareTo(String.valueOf(report.get("startedAt"))) >= 0);
        List<Map<String, Object>> lines = FakeCenter.linesOf(report);
        assertEquals(Arrays.asList("开始 任务=a-first attempt=2", "参数为 x"), FakeCenter.messages(lines));
        assertEquals("info", lines.get(0).get("level"));
        assertEquals("warn", lines.get(1).get("level"));
        assertEquals("开始 任务=a-first attempt=2", lines.get(0).get("message"));
        assertEquals(Arrays.asList("at", "level", "message"), new ArrayList<>(lines.get(0).keySet()));
        assertTrue(String.valueOf(lines.get(0).get("at")).length() > 0);

        assertTrue(threadName.get().startsWith("job-center-run"), threadName.get());
        assertEquals(0L, deadline.get(), "不限时的任务无截止时间");
        assertEquals(1, center.count("/executor/runs/r-ok/report"), "成功的结果只上报一次");
    }

    @Test
    void appSettingsRideOnTheHeartbeatButTheLogLevelStaysLocalAndFiltersRunLogs() throws Exception {
        center = new FakeCenter();
        exe = new JobCenterExecutor(JobCenterSettings.builder().server(center.baseUrl()).app("demo").token(TOKEN)
                .bind("127.0.0.1").port(0).instanceName("inst-1")
                .autoCreate(true).timezone("Asia/Shanghai").retentionDays(-1).logLevel("WARN").build());
        exe.setFlushInterval(Duration.ofMillis(300));
        exe.setFlushLines(32);
        exe.register(job("a-first", ctx -> {
            ctx.logger().debug("调试详情");
            ctx.logger().info("一般信息");
            ctx.logger().warn("警告信息");
            ctx.logger().error("错误信息");
            return "ok";
        }));
        exe.start();

        Map<String, Object> settings = Json.asObject(center.await(FakeCenter.HEARTBEAT, 1, WAIT).body.get("settings"));
        assertEquals(Boolean.TRUE, settings.get("autoCreate"));
        assertEquals("Asia/Shanghai", settings.get("timezone"));
        assertEquals(-1, ((Number) settings.get("retentionDays")).intValue());
        // 日志级别只在本程序内过滤，不随心跳上报
        assertFalse(settings.containsKey("logLevel"), settings.toString());
        assertEquals(3, settings.size(), settings.toString());

        String[] r = call("POST", "/run", Json.write(runRequest("r-lv", "demo", "a-first", "", 0, 0)));
        assertEquals("200", r[0]);
        Map<String, Object> report = awaitReport("r-lv");
        assertEquals("success", report.get("status"));
        // 低于 warn 的日志不记录、不上报
        assertEquals(Arrays.asList("警告信息", "错误信息"), FakeCenter.messages(FakeCenter.linesOf(report)));
    }

    @Test
    void voidMethodsAndOtherReturnValuesBecomeText() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.register(job("void-job", ctx -> null));
        e.register(job("text-job", ctx -> "42"));
        e.start();
        dispatch("r-void", "void-job");
        dispatch("r-text", "text-job");
        Map<String, Object> nothing = awaitReport("r-void");
        assertEquals("success", nothing.get("status"));
        assertFalse(nothing.containsKey("result"), "无返回值时不携带 result");
        assertEquals("42", awaitReport("r-text").get("result"));
    }

    @Test
    void aFailingJobReportsTheErrorAndTheStackTrace() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.register(job("boom", ctx -> {
            ctx.logger().info("即将抛出异常");
            throw new IllegalStateException("boom");
        }));
        e.start();
        dispatch("r-boom", "boom");

        Map<String, Object> report = awaitReport("r-boom");
        assertEquals("failed", report.get("status"));
        assertFalse(report.containsKey("result"));
        String error = String.valueOf(report.get("error"));
        assertTrue(error.contains("IllegalStateException") && error.contains("boom"), error);
        List<Map<String, Object>> lines = FakeCenter.linesOf(report);
        assertEquals("info", lines.get(0).get("level"));
        // 堆栈每行一条日志，第二行起均为 error 级
        assertTrue(lines.size() > 5, "堆栈应有多行，实际 " + lines.size() + " 行");
        StringBuilder stack = new StringBuilder();
        for (Map<String, Object> l : lines.subList(1, lines.size())) {
            assertEquals("error", l.get("level"));
            stack.append(l.get("message")).append('\n');
        }
        String text = stack.toString();
        assertTrue(text.startsWith("java.lang.IllegalStateException: boom\n"), text);
        assertTrue(text.contains("at io.github.lookfukc.jobcenter.ExecutorTest."), text);
        assertTrue(text.contains("JobCenterExecutor"), "堆栈中包含执行器的调用路径：" + text);
    }

    @Test
    void unknownJobsAndOtherAppsFailWithoutRunning() throws Exception {
        JobCenterExecutor e = newExecutor();
        AtomicInteger runs = new AtomicInteger();
        e.register(job("a-first", ctx -> {
            runs.incrementAndGet();
            return "x";
        }));
        e.start();
        dispatch("r-unknown", "nope");
        assertEquals("执行器中不存在该执行对应的任务（应用 demo，任务 nope）",
                awaitReport("r-unknown").get("error"));
        String[] r = call("POST", "/run", Json.write(runRequest("r-other", "other", "a-first", "", 0, 0)));
        assertEquals("200", r[0]);
        Map<String, Object> other = awaitReport("r-other");
        assertEquals("failed", other.get("status"));
        assertEquals("执行器中不存在该执行对应的任务（应用 other，任务 a-first）", other.get("error"));
        assertEquals("", other.get("startedAt"), "未执行的执行不携带开始时间");
        assertEquals(0, runs.get());
    }

    @Test
    void theSameRunIdRunsOnlyOnce() throws Exception {
        JobCenterExecutor e = newExecutor();
        AtomicInteger runs = new AtomicInteger();
        e.register(job("slow", ctx -> {
            runs.incrementAndGet();
            Thread.sleep(400);
            return "x";
        }));
        e.start();
        String[] first = dispatch("r-twice", "slow");
        String[] again = dispatch("r-twice", "slow");
        assertEquals("200", first[0]);
        assertEquals("200", again[0], "同一 runId 重复下发：按已接收应答，不报错");
        assertEquals("{\"accepted\":true}", again[1]);
        awaitReport("r-twice");
        Thread.sleep(500);
        assertEquals(1, runs.get());
    }

    @Test
    void killStopsARunningJobAndNothingIsReportedAfterwards() throws Exception {
        JobCenterExecutor e = newExecutor();
        CountDownLatch started = new CountDownLatch(1);
        AtomicBoolean interrupted = new AtomicBoolean();
        e.register(job("sleeper", ctx -> {
            started.countDown();
            try {
                Thread.sleep(60_000);
            } catch (InterruptedException ie) {
                // 被中断后抛出 InterruptedException：执行器检测到取消标记，按「任务被取消」处理
                interrupted.set(true);
                throw ie;
            }
            return "x";
        }));
        e.start();
        dispatch("r-kill", "sleeper");
        assertTrue(started.await(WAIT, TimeUnit.MILLISECONDS));
        Map<String, Object> running = status("r-kill");
        assertTrue(String.valueOf(running.get("startedAt")).length() > 0, "运行中的执行可查询到开始时间");

        String[] kill = call("POST", "/kill", "{\"runId\":\"r-kill\"}");
        assertEquals("200", kill[0]);
        assertEquals("{\"killed\":true}", kill[1]);
        assertEquals("failed", status("r-kill").get("status"));
        assertEquals("已被终止", status("r-kill").get("error"));
        FakeCenter.until("任务线程被中断", WAIT, interrupted::get);

        // 结果由中心自行记录（终止由中心发起），执行器不再上报
        Thread.sleep(1200);
        assertEquals(0, center.count("/executor/runs/r-kill/report"));
        assertEquals("{\"killed\":false}", call("POST", "/kill", "{\"runId\":\"r-kill\"}")[1], "已结束的执行无法再次终止");
        assertEquals("{\"killed\":false}", call("POST", "/kill", "{\"runId\":\"nope\"}")[1]);
        assertEquals("{\"killed\":false}", call("POST", "/kill", "{}")[1]);
    }

    @Test
    void aJobThatIgnoresInterruptionsStillTimesOut() throws Exception {
        JobCenterExecutor e = newExecutor();
        CountDownLatch release = new CountDownLatch(1);
        AtomicBoolean returned = new AtomicBoolean();
        AtomicLong deadline = new AtomicLong();
        e.register(job("stubborn", ctx -> {
            deadline.set(ctx.deadlineMillis());
            while (true) {
                try {
                    release.await();
                    break;
                } catch (InterruptedException ignored) {
                    // 模拟不响应中断的任务
                }
            }
            returned.set(true);
            return "late";
        }));
        e.start();
        long before = System.currentTimeMillis();
        String[] r = call("POST", "/run", Json.write(runRequest("r-timeout", "demo", "stubborn", "", 1, 0)));
        assertEquals("200", r[0]);

        Map<String, Object> report = awaitReport("r-timeout");
        long elapsed = System.currentTimeMillis() - before;
        assertEquals("failed", report.get("status"));
        assertEquals("执行超时（1s），已取消", report.get("error"));
        assertFalse(report.containsKey("result"));
        assertTrue(elapsed >= 900 && elapsed < 10_000, "到达截止时间即上报，不等待任务结束: " + elapsed + "ms");
        assertTrue(deadline.get() - before >= 800 && deadline.get() - before <= 1300, "截止时间 = 开始时间 + 超时时长");

        release.countDown();
        FakeCenter.until("任务自行结束", WAIT, returned::get);
        Thread.sleep(500);
        assertEquals(1, center.count("/executor/runs/r-timeout/report"), "迟到的结果不再上报");
        assertEquals("", status("r-timeout").get("result"));
    }

    @Test
    void logsArePushedInBatchesAndArriveInOrder() throws Exception {
        JobCenterExecutor e = newExecutor(); // 每批 32 行，每 300ms 推送一次
        AtomicReference<String> problem = new AtomicReference<>();
        e.register(job("chatty", ctx -> {
            for (int i = 0; i < 32; i++) {
                ctx.logger().info("line-" + i, "序号", (long) i);
            }
            // 任务仍在运行，凑满一批即单独推送到中心，此时结果尚未上报
            FakeCenter.awaitValue("第一批日志推送到中心", WAIT,
                    () -> center.count("/executor/runs/r-logs/logs") >= 1 ? Boolean.TRUE : null);
            if (center.count("/executor/runs/r-logs/report") != 0) {
                problem.set("日志推送到中心之前，结果已上报");
                return "x";
            }
            for (int i = 32; i < 100; i++) {
                ctx.logger().info("line-" + i, "序号", (long) i);
            }
            // 后续日志按批推送，不足一批的在间隔到期后推送。等待中心收齐后再结束任务，结果中无需携带日志；
            // 若不等待，任务结束时剩余日志将随结果上报，单独推送的次数取决于线程调度。
            FakeCenter.awaitValue("接收 100 行日志", WAIT,
                    () -> center.allLines("r-logs").size() == 100 ? Boolean.TRUE : null);
            return "x";
        }));
        e.start();
        dispatch("r-logs", "chatty");
        awaitReport("r-logs");

        assertEquals(null, problem.get(), "日志应先于结果上报");
        List<String> expected = new ArrayList<>();
        for (int i = 0; i < 100; i++) {
            expected.add("line-" + i + " 序号=" + i);
        }
        assertEquals(expected, FakeCenter.messages(center.allLines("r-logs")));
        assertTrue(center.count("/executor/runs/r-logs/logs") >= 2, "凑满一批即单独推送，不等待任务结束");
        for (Map<String, Object> line : center.allLines("r-logs")) {
            assertEquals(Arrays.asList("at", "level", "message"), new ArrayList<>(line.keySet()));
            assertEquals("info", line.get("level"));
        }
    }

    @Test
    void aReportIsRetriedWhenTheCenterFailsAndFinallyCarriesTheUnpushedLogs() throws Exception {
        JobCenterExecutor e = newExecutor();
        exe.setFlushInterval(Duration.ofSeconds(60)); // 日志不会提前单独推送
        AtomicInteger tries = new AtomicInteger();
        center.on("/runs/r-retry/report", req -> tries.incrementAndGet() <= 2 ? FakeCenter.Response.fail(500)
                : FakeCenter.Response.OK);
        center.on("/runs/r-reject/report", req -> FakeCenter.Response.fail(400));
        e.register(job("retried", ctx -> {
            ctx.logger().info("line-1");
            return "ok";
        }));
        e.register(job("rejected", ctx -> "x"));
        e.start();
        dispatch("r-retry", "retried");
        dispatch("r-reject", "rejected");

        Map<String, Object> report = awaitReport("r-retry");
        assertEquals("success", report.get("status"));
        assertEquals(Arrays.asList("line-1"), FakeCenter.messages(FakeCenter.linesOf(report)), "未推送的日志随结果一起上报");
        assertEquals(3, tries.get(), "失败两次后第三次上报成功");
        // 中心明确拒绝的不再重试：中心已知该执行不存在
        center.await("/runs/r-reject/report", 1, WAIT);
        Thread.sleep(1500);
        assertEquals(1, center.count("/executor/runs/r-reject/report"));
        assertTrue(center.successfulReports("r-reject").isEmpty());
    }

    @Test
    void aReportWithTooManyLogsIsChunkedUnderTheLimitAndNothingIsLost() throws Exception {
        JobCenterExecutor e = newExecutor();
        int max = 16 << 10; // 单次请求上限压到 16 KB，2000 行约 150 KB，必须分批
        exe.setMaxReportBytes(max);
        int count = 2000;
        String pad = " 0123456789012345678901234567890123456789";
        e.register(job("verbose", ctx -> {
            for (int i = 0; i < count; i++) {
                ctx.logger().info("line-" + i + pad);
            }
            return "ok";
        }));
        e.start();
        dispatch("r-big", "verbose");
        Map<String, Object> report = awaitReport("r-big");
        assertEquals("success", report.get("status"));

        // 单独推送的日志（含终报前的分批推送）：每次请求不超过上限
        List<String> pushed = new ArrayList<>();
        for (FakeCenter.Request p : center.requestsTo("/executor/runs/r-big/logs")) {
            assertTrue(p.raw.getBytes(StandardCharsets.UTF_8).length <= max, "一次推送超过上限: " + p.raw.length());
            pushed.addAll(FakeCenter.messages(FakeCenter.linesOf(p.body, "lines")));
        }
        assertTrue(center.requestsTo("/executor/runs/r-big/logs").size() > 1, "应分多批推送");
        // 终报：请求不超过上限，携带剩下的日志
        FakeCenter.Request req = center.requestsTo("/executor/runs/r-big/report").get(0);
        assertTrue(req.raw.getBytes(StandardCharsets.UTF_8).length <= max, "终报超过上限: " + req.raw.length());
        List<String> all = new ArrayList<>(pushed);
        all.addAll(FakeCenter.messages(FakeCenter.linesOf(report)));
        List<String> expect = new ArrayList<>();
        for (int i = 0; i < count; i++) {
            expect.add("line-" + i + pad);
        }
        assertEquals(expect, all, "分批推送的和随终报携带的按原来的顺序衔接，不丢行也不重复");
    }

    @Test
    void theConfiguredMaxReportBytesLimitsEachPushAndNoLogLineIsLost() throws Exception {
        center = new FakeCenter();
        int max = 64 << 10; // 通过配置把单次请求的上限压到 64 KB
        JobCenterExecutor e = use(center, JobCenterSettings.builder().server(center.baseUrl()).app("demo").token(TOKEN)
                .bind("127.0.0.1").port(0).instanceName("inst-1").version("v1")
                .shutdownTimeout(Duration.ofSeconds(1)).maxReportSize(64).maxReportUnit("KB").build());
        exe.setFlushLines(1 << 20); // 运行期间不推送，全部日志留到终报，由终报前的分批推送按配置的上限切分
        int count = 2000;
        String pad = " 0123456789012345678901234567890123456789";
        e.register(job("verbose", ctx -> {
            for (int i = 0; i < count; i++) {
                ctx.logger().info("line-" + i + pad);
            }
            return "ok";
        }));
        e.start();
        dispatch("r-cfg", "verbose");
        Map<String, Object> report = awaitReport("r-cfg");
        assertEquals("success", report.get("status"));

        List<String> all = new ArrayList<>();
        List<FakeCenter.Request> pushes = center.requestsTo("/executor/runs/r-cfg/logs");
        assertTrue(pushes.size() > 1, "约 150 KB 的日志按 64 KB 的上限应分多批推送，实际 " + pushes.size() + " 批");
        for (FakeCenter.Request p : pushes) {
            assertTrue(p.raw.getBytes(StandardCharsets.UTF_8).length <= max, "一次推送超过配置的上限: " + p.raw.length());
            all.addAll(FakeCenter.messages(FakeCenter.linesOf(p.body, "lines")));
        }
        FakeCenter.Request req = center.requestsTo("/executor/runs/r-cfg/report").get(0);
        assertTrue(req.raw.getBytes(StandardCharsets.UTF_8).length <= max, "终报超过配置的上限: " + req.raw.length());
        all.addAll(FakeCenter.messages(FakeCenter.linesOf(report)));
        List<String> expect = new ArrayList<>();
        for (int i = 0; i < count; i++) {
            expect.add("line-" + i + pad);
        }
        assertEquals(expect, all, "分批推送的和随终报携带的按原来的顺序衔接，不丢行也不重复");
    }

    @Test
    void whenExtraLogsCannotBePushedTheReportKeepsHeadAndTailAndSaysHowManyWereLeftOut() throws Exception {
        JobCenterExecutor e = newExecutor();
        int max = 16 << 10;
        exe.setMaxReportBytes(max);
        exe.setFlushInterval(Duration.ofSeconds(60)); // 日志全部留到终报
        int count = 2000;
        String pad = " 0123456789012345678901234567890123456789";
        AtomicInteger pushes = new AtomicInteger();
        center.on("/runs/r-omit/logs", req -> {
            pushes.incrementAndGet();
            return FakeCenter.Response.fail(500);
        });
        e.register(job("verbose", ctx -> {
            for (int i = 0; i < count; i++) {
                ctx.logger().info("line-" + i + pad);
            }
            return "ok";
        }));
        e.start();
        dispatch("r-omit", "verbose");
        Map<String, Object> report = awaitReport("r-omit");
        assertEquals("success", report.get("status"), "终报不因日志放不下而失败");
        assertTrue(pushes.get() > 0, "先尝试过分批推送");

        FakeCenter.Request req = center.requestsTo("/executor/runs/r-omit/report").get(0);
        assertTrue(req.raw.getBytes(StandardCharsets.UTF_8).length <= max, "终报超过上限: " + req.raw.length());
        List<String> carried = FakeCenter.messages(FakeCenter.linesOf(report));
        int head = -1;
        for (int i = 0; i < carried.size(); i++) {
            if (carried.get(i).startsWith("中间省略")) {
                head = i;
            }
        }
        assertTrue(head > 0 && head < carried.size() - 1, "终报应保留开头和结尾并以说明行分隔: " + carried);
        int tail = carried.size() - head - 1;
        assertEquals("中间省略 " + (count - head - tail) + " 行日志（保留开头 " + head + " 行、结尾 " + tail + " 行）",
                carried.get(head));
        List<String> expect = new ArrayList<>();
        for (int i = 0; i < head; i++) {
            expect.add("line-" + i + pad);
        }
        expect.add(carried.get(head));
        for (int i = count - tail; i < count; i++) {
            expect.add("line-" + i + pad);
        }
        assertEquals(expect, carried, "保留的是开头和结尾的原始行，顺序不变");
    }

    @Test
    void whenTheCenterRejectsTheExtraLogsTheResultIsStillReportedWithoutLogs() throws Exception {
        JobCenterExecutor e = newExecutor();
        int max = 16 << 10;
        exe.setMaxReportBytes(max);
        exe.setFlushLines(1 << 20); // 运行期间不推送，全部日志留到终报
        int count = 2000;
        String pad = " 0123456789012345678901234567890123456789";
        AtomicInteger pushes = new AtomicInteger();
        center.on("/runs/r-rejected/logs", req -> {
            pushes.incrementAndGet();
            return FakeCenter.Response.fail(400); // 明确拒绝：不再重试
        });
        e.register(job("verbose", ctx -> {
            for (int i = 0; i < count; i++) {
                ctx.logger().info("line-" + i + pad);
            }
            return "ok";
        }));
        e.start();
        dispatch("r-rejected", "verbose");
        Map<String, Object> report = awaitReport("r-rejected");
        assertEquals("success", report.get("status"), "中心拒绝日志时结果仍然上报");
        assertEquals(1, pushes.get(), "被明确拒绝后不再推送");
        assertTrue(center.requestsTo("/executor/runs/r-rejected/report").get(0).raw.getBytes(StandardCharsets.UTF_8).length <= max,
                "终报不超过上限");
        assertTrue(FakeCenter.linesOf(report).isEmpty(), "被拒绝的日志不再随终报发送");
    }

    @Test
    void whenTheFirstPushAndReportBothFailTheRetryStillDeliversEveryLogLine() throws Exception {
        JobCenterExecutor e = newExecutor();
        int max = 16 << 10;
        exe.setMaxReportBytes(max);
        exe.setFlushLines(1 << 20); // 运行期间不推送，全部日志留到终报
        int count = 2000;
        String pad = " 0123456789012345678901234567890123456789";
        AtomicInteger pushes = new AtomicInteger();
        AtomicInteger reports = new AtomicInteger();
        // 第一次分批推送和随后的终报都失败（如网络中断），之后中心恢复
        center.on("/runs/r-retry/logs", req -> pushes.incrementAndGet() == 1 ? FakeCenter.Response.fail(500) : FakeCenter.Response.OK);
        center.on("/runs/r-retry/report", req -> reports.incrementAndGet() == 1 ? FakeCenter.Response.fail(500) : FakeCenter.Response.OK);
        e.register(job("verbose", ctx -> {
            for (int i = 0; i < count; i++) {
                ctx.logger().info("line-" + i + pad);
            }
            return "ok";
        }));
        e.start();
        dispatch("r-retry", "verbose");
        Map<String, Object> report = awaitReport("r-retry");
        assertEquals("success", report.get("status"), "中心恢复后重试应上报成功");
        assertEquals(2, reports.get(), "终报第一次失败、第二次成功");

        // 重试成功的终报：不再省略日志，携带的是最后一次推送之后的剩余行
        List<String> carried = FakeCenter.messages(FakeCenter.linesOf(report));
        for (String line : carried) {
            assertFalse(line.startsWith("中间省略"), "重试成功后的终报不应再省略日志");
        }
        // 中心实际收到的 = 推送成功的批次 + 成功终报携带的行（失败的那次推送不算）
        List<String> all = new ArrayList<>();
        int okPushes = 0;
        for (FakeCenter.Request p : center.requestsTo("/executor/runs/r-retry/logs")) {
            if (p.replied != 200) {
                continue;
            }
            okPushes++;
            all.addAll(FakeCenter.messages(FakeCenter.linesOf(p.body, "lines")));
        }
        assertTrue(okPushes > 1, "超出部分应分批推送，实际推送成功 " + okPushes + " 次");
        all.addAll(carried);
        List<String> expect = new ArrayList<>();
        for (int i = 0; i < count; i++) {
            expect.add("line-" + i + pad);
        }
        assertEquals(expect, all, "推送失败的那一批和没推的都留在队列里重推，中心按原来的顺序收齐全部日志");
    }

    // ------------------------------------------------------------------ 关闭

    @Test
    void stopIsNotHeldUpByAPushTheCenterNeverAnswers() throws Exception {
        JobCenterExecutor e = newExecutor(); // 凑满 32 行即推送，关闭最多等待 1 秒
        CountDownLatch release = new CountDownLatch(1);
        CountDownLatch arrived = new CountDownLatch(1);
        center.on("/runs/r-stuck/logs", req -> {
            arrived.countDown();
            try {
                release.await(30, TimeUnit.SECONDS);
            } catch (InterruptedException ignored) {
                Thread.currentThread().interrupt();
            }
            return FakeCenter.Response.OK;
        });
        e.register(job("noisy", ctx -> {
            for (int i = 0; i < 32; i++) {
                ctx.logger().info("line-" + i);
            }
            Thread.sleep(60_000); // 等关闭来取消
            return "x";
        }));
        e.start();
        dispatch("r-stuck", "noisy");
        assertTrue(arrived.await(WAIT, TimeUnit.MILLISECONDS), "第一批日志应推送到中心并卡在那里");

        long before = System.currentTimeMillis();
        exe.stop();
        long elapsed = System.currentTimeMillis() - before;
        release.countDown();
        assertTrue(elapsed < 5_000, "关闭不应等卡住的推送超时: " + elapsed + "ms");
        Map<String, Object> report = awaitReport("r-stuck");
        assertEquals("任务被取消", report.get("error"), "被取消的任务照常上报，没有被卡住的推送挡住");
        List<String> stuckLines = new ArrayList<>();
        for (int i = 0; i < 32; i++) {
            stuckLines.add("line-" + i);
        }
        assertEquals(stuckLines, FakeCenter.messages(FakeCenter.linesOf(report)), "卡住的那批日志随结果上报");
    }

    @Test
    void stopCancelsRunningJobsReportsThemAndReleasesThePort() throws Exception {
        JobCenterExecutor e = newExecutor();
        CountDownLatch both = new CountDownLatch(2);
        CountDownLatch release = new CountDownLatch(1);
        e.register(job("polite", ctx -> {
            both.countDown();
            Thread.sleep(60_000);
            return "x";
        }));
        e.register(job("stubborn", ctx -> {
            both.countDown();
            while (true) {
                try {
                    release.await();
                    return "late";
                } catch (InterruptedException ignored) {
                    // 不响应中断
                }
            }
        }));
        e.start();
        dispatch("r-polite", "polite");
        dispatch("r-stubborn", "stubborn");
        assertTrue(both.await(WAIT, TimeUnit.MILLISECONDS));

        long before = System.currentTimeMillis();
        exe.stop();
        long elapsed = System.currentTimeMillis() - before;
        assertFalse(exe.isRunning());
        assertTrue(elapsed < 10_000, "关闭最多等待 shutdown-timeout，随后上报结果: " + elapsed + "ms");

        assertEquals("任务被取消", awaitReport("r-polite").get("error"), "被中断后抛出 InterruptedException 的按取消处理");
        Map<String, Object> stubborn = awaitReport("r-stubborn");
        assertEquals("failed", stubborn.get("status"));
        assertEquals("执行器关闭，任务未执行完成", stubborn.get("error"));

        try {
            Http.call("GET", url("/healthz"), null);
            fail("停止后端口应已关闭");
        } catch (IOException expected) {
            // 连接失败符合预期
        }
        exe.stop(); // 重复调用无副作用
        release.countDown();

        // 停止后可再次启动
        String oldAddress = exe.address();
        center.clear();
        exe.start();
        assertFalse(oldAddress.equals(exe.address()), "重新启动后端口变更（配置为 0）");
        center.await(FakeCenter.HEARTBEAT, 1, WAIT);
        assertEquals(Arrays.asList("polite", "stubborn"), exe.jobNames(), "已注册的任务保留");
    }

    @Test
    void startingTwiceOrOnATakenPortFailsClearly() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.start();
        IllegalStateException twice = assertThrows(IllegalStateException.class, e::start);
        assertEquals("执行器已经在运行", twice.getMessage());

        int port = Integer.parseInt(e.address().substring(e.address().lastIndexOf(':') + 1));
        JobCenterExecutor second = new JobCenterExecutor(JobCenterSettings.builder().server(center.baseUrl()).app("demo")
                .token(TOKEN).bind("127.0.0.1").port(port).build());
        IllegalStateException taken = assertThrows(IllegalStateException.class, second::start);
        assertTrue(taken.getMessage().contains("执行器监听 127.0.0.1:" + port + " 失败"), taken.getMessage());
        second.stop();
    }

    @Test
    void withoutAServerAddressNothingValidatesAndTheExecutorRefusesToStart() {
        JobCenterSettings off = JobCenterSettings.builder().app("demo").token(TOKEN).build();
        assertDoesNotThrow(off::validate, "未配置地址时不校验，应用正常启动");
        JobCenterExecutor idle = new JobCenterExecutor(off);
        assertFalse(idle.isRunning());
        IllegalStateException e = assertThrows(IllegalStateException.class, idle::start);
        assertTrue(e.getMessage().contains("job-center.server"), e.getMessage());
        assertFalse(idle.isRunning());
    }

    // ------------------------------------------------------------------ 注册、HTTP 边界

    @Test
    void jobsAreRegisteredOnceAndListedInNameOrder() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.register(job("b-second", ctx -> "x"));
        e.register(job("a-first", ctx -> "x"));
        assertEquals(Arrays.asList("a-first", "b-second"), e.jobNames());
        IllegalArgumentException dup = assertThrows(IllegalArgumentException.class, () -> e.register(job("a-first", ctx -> "y")));
        assertTrue(dup.getMessage().contains("任务 a-first 重复注册"), dup.getMessage());
        assertThrows(IllegalArgumentException.class, () -> e.register((JobDefinition) null));
        assertThrows(IllegalArgumentException.class, () -> new JobCenterExecutor(null));
    }

    @Test
    void everyEndpointButHealthzNeedsTheToken() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.start();
        String[] health = Http.call("GET", url("/healthz"), null);
        assertEquals("200", health[0]);
        assertEquals("{\"status\":\"ok\"}", health[1]);

        String[][] denied = { Http.call("POST", url("/run"), "{\"runId\":\"x\"}"),
                Http.call("POST", url("/run"), "{\"runId\":\"x\"}", JobCenterExecutor.TOKEN_HEADER, "wrong-token-wrong"),
                Http.call("POST", url("/kill"), "{\"runId\":\"x\"}"),
                Http.call("GET", url("/run/x/status"), null) };
        for (String[] r : denied) {
            assertEquals("401", r[0], Arrays.toString(r));
            assertEquals("执行器令牌无效", object(r[1]).get("msg"));
            assertEquals(401L, object(r[1]).get("code"));
        }
        assertEquals(0, center.requestsTo("executor").size(), "令牌无效的请求不会转发到中心");
    }

    @Test
    void badRequestsAreRejectedAndNegativeNumbersAreClamped() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.register(job("echo", ctx -> "attempt=" + ctx.attempt() + " deadline=" + ctx.deadlineMillis()));
        e.start();

        String[][] bad = { call("POST", "/run", "not json"),
                call("POST", "/run", "{\"app\":\"demo\"}"), call("POST", "/run", "{\"runId\":\"bad id!\"}"),
                call("POST", "/kill", "{") };
        for (String[] r : bad) {
            assertEquals("400", r[0], Arrays.toString(r));
        }
        assertTrue(bad[0][1].contains("请求内容无法解析"), bad[0][1]);
        assertTrue(bad[1][1].contains("runId 不合法"), bad[1][1]);
        assertTrue(bad[2][1].contains("runId 不合法"), bad[2][1]);

        StringBuilder big = new StringBuilder("{\"runId\":\"r-big\",\"param\":\"");
        for (int i = 0; i < JobCenterExecutor.MAX_REQUEST_BYTES / 16 + 16; i++) {
            big.append("0123456789abcdef");
        }
        try {
            String[] tooBig = call("POST", "/run", big.append("\"}").toString());
            assertEquals("400", tooBig[0]);
            assertTrue(tooBig[1].contains("请求内容过大"), tooBig[1]);
        } catch (IOException rejected) {
            // 读取正文过程中即被拒收、连接被断开，同样属于拒收
        }

        String[] nope = call("GET", "/nope", null);
        assertEquals("404", nope[0]);
        assertEquals("执行器不支持该接口: GET /nope", object(nope[1]).get("msg"));
        assertEquals("执行器不支持该接口: DELETE /run", object(call("DELETE", "/run", null)[1]).get("msg"));
        assertEquals("执行器中不存在该执行", object(call("GET", "/run/nope/status", null)[1]).get("msg"));
        assertEquals("执行器中不存在该执行", object(call("GET", "/run//status", null)[1]).get("msg"));

        // 负数不拒绝，按 0 处理
        String[] clamped = call("POST", "/run", Json.write(runRequest("r-clamp", "demo", "echo", "", -5, -3)));
        assertEquals("200", clamped[0]);
        assertEquals("attempt=0 deadline=0", awaitReport("r-clamp").get("result"));
    }

    @Test
    void shardNumbersReachTheJobAndNegativeOnesAreClamped() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.register(job("piece", ctx -> "shard=" + ctx.shardIndex() + "/" + ctx.shardTotal()));
        e.start();

        // 分片广播：中心下发时带着分片号
        Map<String, Object> req = runRequest("r-shard", "demo", "piece", "", 0, 0);
        req.put("shardIndex", 1);
        req.put("shardTotal", 3);
        assertEquals("200", call("POST", "/run", Json.write(req))[0]);
        assertEquals("shard=1/3", awaitReport("r-shard").get("result"));

        // 未携带分片号或分片号为负数：均为 0/0，任务按不分片处理
        assertEquals("200", dispatch("r-plain", "piece")[0]);
        assertEquals("shard=0/0", awaitReport("r-plain").get("result"));
        Map<String, Object> negative = runRequest("r-neg", "demo", "piece", "", 0, 0);
        negative.put("shardIndex", -2);
        negative.put("shardTotal", -9);
        assertEquals("200", call("POST", "/run", Json.write(negative))[0]);
        assertEquals("shard=0/0", awaitReport("r-neg").get("result"));
    }

    @Test
    void oldFinishedRunsAreForgottenAfterAWhile() throws Exception {
        JobCenterExecutor e = newExecutor();
        exe.setMaxKept(3);
        e.register(job("quick", ctx -> "x"));
        e.start();
        for (int i = 1; i <= 5; i++) {
            assertEquals("200", dispatch("r" + i, "quick")[0]);
            assertEquals("success", awaitReport("r" + i).get("status"));
        }
        // 最多保留 3 条已结束的执行：第 5 次下发前已有 4 条结束，最早的一条被清除
        assertEquals("执行器中不存在该执行", object(call("GET", "/run/r1/status", null)[1]).get("msg"));
        for (int i = 2; i <= 5; i++) {
            assertEquals("success", status("r" + i).get("status"));
        }
    }

    @Test
    void durationsAreWrittenTheWayTheGoSdkWritesThemAndJitterStaysWithinTenPercent() {
        assertEquals("45s", JobCenterExecutor.goDuration(45));
        assertEquals("1m30s", JobCenterExecutor.goDuration(90));
        assertEquals("2m0s", JobCenterExecutor.goDuration(120));
        assertEquals("1h2m3s", JobCenterExecutor.goDuration(3723));
        assertEquals("0s", JobCenterExecutor.goDuration(0));
        Duration d = Duration.ofSeconds(30);
        for (int i = 0; i < 200; i++) {
            Duration j = JobCenterExecutor.jitter(d);
            assertTrue(j.toNanos() >= Duration.ofSeconds(27).toNanos() && j.toNanos() <= Duration.ofSeconds(33).toNanos(), j.toString());
        }
        assertTrue(JobCenterExecutor.jitter(Duration.ZERO).isZero());
    }
}
