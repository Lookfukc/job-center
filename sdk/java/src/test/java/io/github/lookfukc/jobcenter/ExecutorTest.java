package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.io.IOException;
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

/** 执行器对着假调度中心跑：心跳、下发、日志、结果、终止、超时、重试、关闭。 */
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

    // ------------------------------------------------------------------ 工具

    private JobCenterExecutor newExecutor() throws IOException {
        center = new FakeCenter();
        return use(center);
    }

    /** 在已有的假中心上建执行器：随机端口、日志 300ms 一推、心跳失败 200ms 重试、关闭最多等 1 秒。 */
    private JobCenterExecutor use(FakeCenter c) {
        exe = new JobCenterExecutor(JobCenterSettings.builder().server(c.baseUrl()).app("demo").token(TOKEN)
                .bind("127.0.0.1").port(0).instanceName("inst-1").version("v1")
                .shutdownTimeout(Duration.ofSeconds(1)).build());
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

    /** 中心下发一次执行（应用 demo、不限时、第一次），返回 {状态码, 正文}。 */
    private String[] dispatch(String runId, String job) throws IOException {
        return call("POST", "/run", Json.write(runRequest(runId, "demo", job, "", 0, 0)));
    }

    private static Map<String, Object> object(String text) {
        return Json.asObject(Json.parse(text));
    }

    /** 等某次执行被中心收下的结果，返回它。 */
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
        assertEquals(TOKEN, h.header(JobCenterExecutor.TOKEN_HEADER), "心跳带令牌");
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
        // 应用设置随心跳报上去；没写的项不带
        Map<String, Object> settings = Json.asObject(h.body.get("settings"));
        assertEquals(Boolean.FALSE, settings.get("autoCreate"));
        assertEquals(1, settings.size(), "没写的项不带：" + settings);

        FakeCenter.awaitValue("心跳间隔改成中心说的 2 秒", WAIT,
                () -> e.heartbeatInterval().equals(Duration.ofSeconds(2)) ? Boolean.TRUE : null);

        // 启动之后登记的任务，下一次心跳就带上；清单按名字排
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
        FakeCenter.awaitValue("心跳连上之后的间隔", WAIT,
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

    // ------------------------------------------------------------------ 跑任务

    @Test
    void aJobRunsAndItsResultAndLogsReachTheCenter() throws Exception {
        JobCenterExecutor e = newExecutor();
        AtomicReference<String> threadName = new AtomicReference<>();
        AtomicLong deadline = new AtomicLong(-1);
        e.register(job("a-first", ctx -> {
            threadName.set(Thread.currentThread().getName());
            deadline.set(ctx.deadlineMillis());
            ctx.logger().info("开始", "任务", ctx.jobName(), "attempt", ctx.attempt());
            ctx.logger().warn("参数是 " + ctx.param());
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
        assertTrue(String.valueOf(report.get("startedAt")).length() > 0, "startedAt 是格式化的时间");
        assertTrue(String.valueOf(report.get("finishedAt")).compareTo(String.valueOf(report.get("startedAt"))) >= 0);
        List<Map<String, Object>> lines = FakeCenter.linesOf(report);
        assertEquals(Arrays.asList("开始 任务=a-first attempt=2", "参数是 x"), FakeCenter.messages(lines));
        assertEquals("info", lines.get(0).get("level"));
        assertEquals("warn", lines.get(1).get("level"));
        assertEquals("开始 任务=a-first attempt=2", lines.get(0).get("message"));
        assertEquals(Arrays.asList("at", "level", "message"), new ArrayList<>(lines.get(0).keySet()));
        assertTrue(String.valueOf(lines.get(0).get("at")).length() > 0);

        assertTrue(threadName.get().startsWith("job-center-run"), threadName.get());
        assertEquals(0L, deadline.get(), "不限时的任务没有截止时间");
        assertEquals(1, center.count("/executor/runs/r-ok/report"), "成功的结果只报一次");
    }

    @Test
    void appSettingsRideOnTheHeartbeatAndTheLogLevelFiltersRunLogs() throws Exception {
        center = new FakeCenter();
        exe = new JobCenterExecutor(JobCenterSettings.builder().server(center.baseUrl()).app("demo").token(TOKEN)
                .bind("127.0.0.1").port(0).instanceName("inst-1")
                .autoCreate(true).timezone("Asia/Shanghai").retentionDays(-1).logLevel("WARN").build());
        exe.setFlushInterval(Duration.ofMillis(300));
        exe.setFlushLines(32);
        exe.register(job("a-first", ctx -> {
            ctx.logger().debug("太细了");
            ctx.logger().info("普通");
            ctx.logger().warn("注意");
            ctx.logger().error("出错了");
            return "ok";
        }));
        exe.start();

        Map<String, Object> settings = Json.asObject(center.await(FakeCenter.HEARTBEAT, 1, WAIT).body.get("settings"));
        assertEquals(Boolean.TRUE, settings.get("autoCreate"));
        assertEquals("Asia/Shanghai", settings.get("timezone"));
        assertEquals(-1, ((Number) settings.get("retentionDays")).intValue());
        assertEquals("warn", settings.get("logLevel"));
        assertEquals(4, settings.size(), settings.toString());

        String[] r = call("POST", "/run", Json.write(runRequest("r-lv", "demo", "a-first", "", 0, 0)));
        assertEquals("200", r[0]);
        Map<String, Object> report = awaitReport("r-lv");
        assertEquals("success", report.get("status"));
        // 低于 warn 的不记、不报
        assertEquals(Arrays.asList("注意", "出错了"), FakeCenter.messages(FakeCenter.linesOf(report)));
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
        assertFalse(nothing.containsKey("result"), "没有返回值就不带 result");
        assertEquals("42", awaitReport("r-text").get("result"));
    }

    @Test
    void aFailingJobReportsTheErrorAndTheStackTrace() throws Exception {
        JobCenterExecutor e = newExecutor();
        e.register(job("boom", ctx -> {
            ctx.logger().info("马上要出错");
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
        // 堆栈一行一条日志，从第二行起都是 error 级
        assertTrue(lines.size() > 5, "堆栈有很多行，实际 " + lines.size() + " 行");
        StringBuilder stack = new StringBuilder();
        for (Map<String, Object> l : lines.subList(1, lines.size())) {
            assertEquals("error", l.get("level"));
            stack.append(l.get("message")).append('\n');
        }
        String text = stack.toString();
        assertTrue(text.startsWith("java.lang.IllegalStateException: boom\n"), text);
        assertTrue(text.contains("at io.github.lookfukc.jobcenter.ExecutorTest."), text);
        assertTrue(text.contains("JobCenterExecutor"), "堆栈里有执行器自己的调用路径：" + text);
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
        assertEquals("执行器里没有这次执行对应的任务（应用 demo，任务 nope）",
                awaitReport("r-unknown").get("error"));
        String[] r = call("POST", "/run", Json.write(runRequest("r-other", "other", "a-first", "", 0, 0)));
        assertEquals("200", r[0]);
        Map<String, Object> other = awaitReport("r-other");
        assertEquals("failed", other.get("status"));
        assertEquals("执行器里没有这次执行对应的任务（应用 other，任务 a-first）", other.get("error"));
        assertEquals("", other.get("startedAt"), "没跑过的执行没有开始时间");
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
        assertEquals("200", again[0], "同一个 runId 再来一次：按已收下回，不报错");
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
                // 被打断后抛 InterruptedException：执行器看到取消标记，按「任务被取消」处理
                interrupted.set(true);
                throw ie;
            }
            return "x";
        }));
        e.start();
        dispatch("r-kill", "sleeper");
        assertTrue(started.await(WAIT, TimeUnit.MILLISECONDS));
        Map<String, Object> running = status("r-kill");
        assertTrue(String.valueOf(running.get("startedAt")).length() > 0, "跑着的执行查得到开始时间");

        String[] kill = call("POST", "/kill", "{\"runId\":\"r-kill\"}");
        assertEquals("200", kill[0]);
        assertEquals("{\"killed\":true}", kill[1]);
        assertEquals("failed", status("r-kill").get("status"));
        assertEquals("已被终止", status("r-kill").get("error"));
        FakeCenter.until("任务线程被打断", WAIT, interrupted::get);

        // 结果中心自己知道（是它下的终止），执行器不再报
        Thread.sleep(1200);
        assertEquals(0, center.count("/executor/runs/r-kill/report"));
        assertEquals("{\"killed\":false}", call("POST", "/kill", "{\"runId\":\"r-kill\"}")[1], "已经结束的不能再终止");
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
                    // 假装有任务不听打断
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
        assertTrue(elapsed >= 900 && elapsed < 10_000, "到点就报，不用等任务自己结束: " + elapsed + "ms");
        assertTrue(deadline.get() - before >= 800 && deadline.get() - before <= 1300, "截止时间 = 开始 + 超时");

        release.countDown();
        FakeCenter.until("任务自己跑完了", WAIT, returned::get);
        Thread.sleep(500);
        assertEquals(1, center.count("/executor/runs/r-timeout/report"), "迟到的结果不再报");
        assertEquals("", status("r-timeout").get("result"));
    }

    @Test
    void logsArePushedInBatchesAndArriveInOrder() throws Exception {
        JobCenterExecutor e = newExecutor(); // 一批 32 行，300ms 推一次
        AtomicReference<String> problem = new AtomicReference<>();
        e.register(job("chatty", ctx -> {
            for (int i = 0; i < 32; i++) {
                ctx.logger().info("line-" + i, "序号", (long) i);
            }
            // 任务还在跑，攒够一批就该单独推到中心：这时候结果还没报
            FakeCenter.awaitValue("第一批日志推到中心", WAIT,
                    () -> center.count("/executor/runs/r-logs/logs") >= 1 ? Boolean.TRUE : null);
            if (center.count("/executor/runs/r-logs/report") != 0) {
                problem.set("日志推到中心的时候，结果已经报了");
                return "x";
            }
            for (int i = 32; i < 100; i++) {
                ctx.logger().info("line-" + i, "序号", (long) i);
            }
            // 后面的按批推，最后不够一批的到了间隔也会推。等中心收齐再结束，结果里不用带日志；
            // 不等的话任务一结束剩下的就随结果报走了，单独推了几次全看线程谁快。
            FakeCenter.awaitValue("收齐 100 行日志", WAIT,
                    () -> center.allLines("r-logs").size() == 100 ? Boolean.TRUE : null);
            return "x";
        }));
        e.start();
        dispatch("r-logs", "chatty");
        awaitReport("r-logs");

        assertEquals(null, problem.get(), "日志要走在结果前面");
        List<String> expected = new ArrayList<>();
        for (int i = 0; i < 100; i++) {
            expected.add("line-" + i + " 序号=" + i);
        }
        assertEquals(expected, FakeCenter.messages(center.allLines("r-logs")));
        assertTrue(center.count("/executor/runs/r-logs/logs") >= 2, "攒够一批就单独推，不等任务结束");
        for (Map<String, Object> line : center.allLines("r-logs")) {
            assertEquals(Arrays.asList("at", "level", "message"), new ArrayList<>(line.keySet()));
            assertEquals("info", line.get("level"));
        }
    }

    @Test
    void aReportIsRetriedWhenTheCenterFailsAndFinallyCarriesTheUnpushedLogs() throws Exception {
        JobCenterExecutor e = newExecutor();
        exe.setFlushInterval(Duration.ofSeconds(60)); // 日志不会先被单独推走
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
        assertEquals(Arrays.asList("line-1"), FakeCenter.messages(FakeCenter.linesOf(report)), "没推出去的日志跟着结果走");
        assertEquals(3, tries.get(), "失败两次，第三次报上去");
        // 中心明确拒绝的不再重试：它已经知道这次执行不存在了
        center.await("/runs/r-reject/report", 1, WAIT);
        Thread.sleep(1500);
        assertEquals(1, center.count("/executor/runs/r-reject/report"));
        assertTrue(center.successfulReports("r-reject").isEmpty());
    }

    // ------------------------------------------------------------------ 关闭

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
                    // 不听打断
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
        assertTrue(elapsed < 10_000, "关闭最多等 shutdown-timeout，再去报结果: " + elapsed + "ms");

        assertEquals("任务被取消", awaitReport("r-polite").get("error"), "被打断后抛 InterruptedException 的按取消算");
        Map<String, Object> stubborn = awaitReport("r-stubborn");
        assertEquals("failed", stubborn.get("status"));
        assertEquals("执行器关闭，任务没有跑完", stubborn.get("error"));

        try {
            Http.call("GET", url("/healthz"), null);
            fail("停了之后端口应该关掉");
        } catch (IOException expected) {
            // 连不上才对
        }
        exe.stop(); // 重复调没事
        release.countDown();

        // 停了还能再启动
        String oldAddress = exe.address();
        center.clear();
        exe.start();
        assertFalse(oldAddress.equals(exe.address()), "重新启动换一个端口（配置的是 0）");
        center.await(FakeCenter.HEARTBEAT, 1, WAIT);
        assertEquals(Arrays.asList("polite", "stubborn"), exe.jobNames(), "登记过的任务还在");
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
        assertDoesNotThrow(off::validate, "没配地址就不校验，应用照常启动");
        JobCenterExecutor idle = new JobCenterExecutor(off);
        assertFalse(idle.isRunning());
        IllegalStateException e = assertThrows(IllegalStateException.class, idle::start);
        assertTrue(e.getMessage().contains("job-center.server"), e.getMessage());
        assertFalse(idle.isRunning());
    }

    // ------------------------------------------------------------------ 登记、HTTP 边界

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
            assertEquals("执行器接入令牌不对", object(r[1]).get("msg"));
            assertEquals(401L, object(r[1]).get("code"));
        }
        assertEquals(0, center.requestsTo("executor").size(), "令牌不对的请求执行器不会去麻烦中心");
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
        assertTrue(bad[0][1].contains("请求内容读不出来"), bad[0][1]);
        assertTrue(bad[1][1].contains("runId 不合法"), bad[1][1]);
        assertTrue(bad[2][1].contains("runId 不合法"), bad[2][1]);

        StringBuilder big = new StringBuilder("{\"runId\":\"r-big\",\"param\":\"");
        for (int i = 0; i < JobCenterExecutor.MAX_REQUEST_BYTES / 16 + 16; i++) {
            big.append("0123456789abcdef");
        }
        try {
            String[] tooBig = call("POST", "/run", big.append("\"}").toString());
            assertEquals("400", tooBig[0]);
            assertTrue(tooBig[1].contains("请求内容太大"), tooBig[1]);
        } catch (IOException rejected) {
            // 正文读到一半就拒收、连接被断掉，也是拒收
        }

        String[] nope = call("GET", "/nope", null);
        assertEquals("404", nope[0]);
        assertEquals("执行器没有这个接口: GET /nope", object(nope[1]).get("msg"));
        assertEquals("执行器没有这个接口: DELETE /run", object(call("DELETE", "/run", null)[1]).get("msg"));
        assertEquals("执行器不认识这次执行", object(call("GET", "/run/nope/status", null)[1]).get("msg"));
        assertEquals("执行器不认识这次执行", object(call("GET", "/run//status", null)[1]).get("msg"));

        // 负数不拒，按 0 算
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

        // 不带分片号、或者写了负数：都是 0/0，任务按不分片处理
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
        // 最多留 3 条结束的执行：第 5 次下发前有 4 条结束的，最老的那条被清掉
        assertEquals("执行器不认识这次执行", object(call("GET", "/run/r1/status", null)[1]).get("msg"));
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
