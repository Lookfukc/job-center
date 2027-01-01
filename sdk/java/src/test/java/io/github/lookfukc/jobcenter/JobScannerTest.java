package io.github.lookfukc.jobcenter;

import org.aopalliance.intercept.MethodInterceptor;
import org.aopalliance.intercept.MethodInvocation;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.springframework.aop.framework.ProxyFactory;
import org.springframework.context.annotation.AnnotationConfigApplicationContext;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.context.annotation.Lazy;
import org.springframework.core.env.MapPropertySource;

import java.io.IOException;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

/**
 * Spring 装配：注解方法和 JobDefinition bean 被扫描并上报给中心；代理、懒加载、重名、错误的方法签名、关闭、停止后重启、关闭容器。
 * 不启动 Spring Boot，只使用 Spring 自身的容器——Boot 2 和 Boot 3 在这一层行为一致。
 */
class JobScannerTest {
    private static final String TOKEN = "0123456789abcdef";
    private static final long WAIT = 15_000;

    /** 代理上的通知被调用的次数（JDK 代理和 CGLIB 代理共用） */
    private static final AtomicInteger PROXY_HITS = new AtomicInteger();

    private FakeCenter center;
    private AnnotationConfigApplicationContext ctx;

    @AfterEach
    void tearDown() {
        PROXY_HITS.set(0);
        if (ctx != null) {
            ctx.close();
        }
        if (center != null) {
            center.close();
        }
    }

    // ------------------------------------------------------------------ 工具

    /** 启动一个容器：自动装配加指定的配置类，指向新启动的模拟中心。 */
    private AnnotationConfigApplicationContext start(Class<?>... configs) throws IOException {
        if (center != null) {
            center.close();
        }
        center = new FakeCenter();
        Map<String, Object> props = baseProps();
        props.put("job-center.server", center.baseUrl());
        return open(props, configs);
    }

    private AnnotationConfigApplicationContext open(Map<String, Object> props, Class<?>... configs) {
        ctx = new AnnotationConfigApplicationContext();
        ctx.getEnvironment().getPropertySources().addFirst(new MapPropertySource("test", props));
        ctx.register(JobCenterAutoConfiguration.class);
        ctx.register(configs);
        ctx.refresh();
        return ctx;
    }

    /** 随机端口、只监听本机、关闭时最多等待 1 秒；未设置 job-center.server。 */
    private static Map<String, Object> baseProps() {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("job-center.token", TOKEN);
        m.put("job-center.app", "demo");
        m.put("job-center.bind", "127.0.0.1");
        m.put("job-center.port", "0");
        m.put("job-center.shutdown-timeout", "1s");
        return m;
    }

    /** 等待心跳携带 n 个任务，返回该任务清单。 */
    private List<Map<String, Object>> awaitJobs(int n) throws InterruptedException {
        return FakeCenter.awaitValue("心跳中的任务达到 " + n + " 个", WAIT, () -> {
            List<FakeCenter.Request> beats = center.requestsTo(FakeCenter.HEARTBEAT);
            if (beats.isEmpty()) {
                return null;
            }
            List<Map<String, Object>> jobs = jobsOf(beats.get(beats.size() - 1));
            return jobs.size() == n ? jobs : null;
        });
    }

    private static List<Map<String, Object>> jobsOf(FakeCenter.Request heartbeat) {
        List<Map<String, Object>> out = new ArrayList<>();
        for (Object item : Json.asArray(heartbeat.body.get("jobs"))) {
            out.add(Json.asObject(item));
        }
        return out;
    }

    private static List<String> namesOf(List<Map<String, Object>> jobs) {
        List<String> out = new ArrayList<>();
        for (Map<String, Object> job : jobs) {
            out.add(String.valueOf(job.get("name")));
        }
        return out;
    }

    private static Map<String, Object> jobNamed(List<Map<String, Object>> jobs, String name) {
        for (Map<String, Object> job : jobs) {
            if (name.equals(job.get("name"))) {
                return job;
            }
        }
        throw new AssertionError("任务清单中不存在 " + name + "：" + namesOf(jobs));
    }

    /** 中心下发一次执行，返回 {状态码, 正文}。 */
    private String[] dispatchTo(String address, String job, String runId) throws IOException {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("runId", runId);
        m.put("app", "demo");
        m.put("jobName", job);
        m.put("param", "");
        m.put("timeoutSec", 0);
        m.put("attempt", 0);
        return Http.call("POST", "http://" + address + "/run", Json.write(m), JobCenterExecutor.TOKEN_HEADER, TOKEN);
    }

    private String[] dispatch(String job, String runId) throws IOException {
        return dispatchTo(ctx.getBean(JobCenterExecutor.class).address(), job, runId);
    }

    private Map<String, Object> awaitReport(String runId) throws InterruptedException {
        return FakeCenter.awaitValue("结果 " + runId, WAIT,
                () -> center.successfulReports(runId).isEmpty() ? null : center.successfulReports(runId).get(0));
    }

    /** 执行一个任务，断言其成功且结果为 expected，返回结果。 */
    private Map<String, Object> runAndExpect(String job, String expected) throws Exception {
        String runId = "r-" + UUID.randomUUID();
        String[] r = dispatch(job, runId);
        assertEquals("200", r[0], r[1]);
        Map<String, Object> report = awaitReport(runId);
        assertEquals("success", report.get("status"), String.valueOf(report));
        assertEquals(expected, report.get("result"), String.valueOf(report));
        return report;
    }

    /**
     * 启动容器，逐层解析失败原因，返回最内层的异常消息。
     * 扫描在所有 bean 创建完成后执行，Spring 不为其包装异常，抛出的即扫描本身的异常消息。
     */
    private String startupFailure(Class<?> config) throws IOException {
        RuntimeException e = assertThrows(RuntimeException.class, () -> start(config), "启动应失败");
        Throwable root = e;
        while (root.getCause() != null) {
            root = root.getCause();
        }
        return String.valueOf(root.getMessage());
    }

    /** 同 start，但模拟中心从第一次心跳起要求每 heartbeatSec 秒一次。 */
    private AnnotationConfigApplicationContext startWithHeartbeatEvery(int heartbeatSec, Class<?>... configs)
            throws IOException {
        if (center != null) {
            center.close();
        }
        center = new FakeCenter();
        center.heartbeatSec = heartbeatSec;
        Map<String, Object> props = baseProps();
        props.put("job-center.server", center.baseUrl());
        return open(props, configs);
    }

    // ------------------------------------------------------------------ 注册与运行

    public static class PlainJobs {
        @JobCenterJob(name = "plain.hello")
        public String hello() {
            return "hello from " + PlainJobs.class.getSimpleName();
        }

        @JobCenterJob(name = "plain.full", title = "全套", description = "每个字段都写", cron = "0 0 3 * * *", param = "p=1",
                timeoutSec = 60, blockStrategy = BlockStrategy.DISCARD, routeStrategy = RouteStrategy.ROUND,
                retryCount = 2, retryIntervalSec = 30)
        public String full(JobContext ctx) {
            return ctx.jobName() + "/" + ctx.param();
        }
    }

    @Configuration
    static class PlainConfig {
        @Bean
        PlainJobs plainJobs() {
            return new PlainJobs();
        }

        @Bean
        JobDefinition cleanupJob() {
            return JobDefinition.builder().name("cleanup").title("清理").timeout(Duration.ofSeconds(5))
                    .handler(ctx -> "cleaned " + ctx.jobName()).build();
        }
    }

    @Test
    void annotatedMethodsAndDefinitionBeansAreReportedOnTheFirstHeartbeatAndRun() throws Exception {
        start(PlainConfig.class);

        List<Map<String, Object>> jobs = awaitJobs(3);
        assertEquals(Arrays.asList("cleanup", "plain.full", "plain.hello"), namesOf(jobs), "按名称排序");

        Map<String, Object> full = jobNamed(jobs, "plain.full");
        assertEquals("全套", full.get("title"));
        assertEquals("每个字段都写", full.get("description"));
        assertEquals("0 0 3 * * *", full.get("cron"));
        assertEquals("p=1", full.get("param"));
        assertEquals(60L, full.get("timeoutSec"));
        assertEquals("discard", full.get("blockStrategy"));
        assertEquals("round", full.get("routeStrategy"));
        assertEquals(2L, full.get("retryCount"));
        assertEquals(30L, full.get("retryIntervalSec"));

        Map<String, Object> hello = jobNamed(jobs, "plain.hello");
        assertEquals(new HashSet<>(Arrays.asList("name", "blockStrategy", "routeStrategy")), hello.keySet(),
                "未设置的字段不上报，只携带名称和两个默认策略：" + hello);
        assertEquals("serial", hello.get("blockStrategy"));
        assertEquals("first", hello.get("routeStrategy"));

        Map<String, Object> cleanup = jobNamed(jobs, "cleanup");
        assertEquals("清理", cleanup.get("title"));
        assertEquals(5L, cleanup.get("timeoutSec"));

        runAndExpect("plain.hello", "hello from PlainJobs");
        runAndExpect("cleanup", "cleaned cleanup");
    }

    @Test
    void theJobContextCarriesWhatTheCenterSent() throws Exception {
        start(PlainConfig.class);
        awaitJobs(3);
        String runId = "r-" + UUID.randomUUID();
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("runId", runId);
        m.put("app", "demo");
        m.put("jobName", "plain.full");
        m.put("param", "day=7");
        m.put("timeoutSec", 120);
        m.put("attempt", 2);
        String[] r = Http.call("POST", "http://" + ctx.getBean(JobCenterExecutor.class).address() + "/run",
                Json.write(m), JobCenterExecutor.TOKEN_HEADER, TOKEN);
        assertEquals("200", r[0], r[1]);
        Map<String, Object> report = awaitReport(runId);
        assertEquals("success", report.get("status"), String.valueOf(report));
        assertEquals("plain.full/day=7", report.get("result"));
    }

    // ------------------------------------------------------------------ 代理

    interface Greeter {
        @JobCenterJob(name = "greeter.hi")
        String greet();

        String bye();
    }

    static class PoliteGreeter implements Greeter {
        @Override
        public String greet() {
            return "hi";
        }

        @Override
        @JobCenterJob(name = "greeter.bye")
        public String bye() {
            return "bye";
        }

        /** 不在接口上：无法通过 JDK 代理调用，只能绕过代理。 */
        @JobCenterJob(name = "greeter.secret")
        public String secret() {
            return "secret";
        }
    }

    static final class CountingAdvice implements MethodInterceptor {
        @Override
        public Object invoke(MethodInvocation invocation) throws Throwable {
            PROXY_HITS.incrementAndGet();
            return invocation.proceed();
        }
    }

    @Configuration
    static class GreeterConfig {
        /** 实现类实现了接口，ProxyFactory 默认生成 JDK 动态代理。 */
        @Bean
        Greeter greeter() {
            ProxyFactory f = new ProxyFactory(new PoliteGreeter());
            f.addAdvice(new CountingAdvice());
            return (Greeter) f.getProxy();
        }
    }

    @Test
    void jdkProxiesAreSeenThroughAndCallsGoThroughTheProxy() throws Exception {
        start(GreeterConfig.class);

        List<Map<String, Object>> jobs = awaitJobs(3);
        assertEquals(Arrays.asList("greeter.bye", "greeter.hi", "greeter.secret"), namesOf(jobs),
                "注解写在接口方法上、实现方法上、接口之外的方法上，均应被识别");

        runAndExpect("greeter.hi", "hi");
        runAndExpect("greeter.bye", "bye");
        assertEquals(2, PROXY_HITS.get(), "接口上有的方法应经过代理，事务等通知才生效");

        PROXY_HITS.set(0);
        runAndExpect("greeter.secret", "secret");
        assertEquals(0, PROXY_HITS.get(), "接口上没有的方法只能绕过代理直接调用目标对象");
    }

    public static class TimedJobs {
        @JobCenterJob(name = "timed.tick")
        public String tick() {
            return "tick";
        }
    }

    @Configuration
    static class TimedConfig {
        /** 强制使用 CGLIB（子类代理）。 */
        @Bean
        TimedJobs timedJobs() {
            ProxyFactory f = new ProxyFactory(new TimedJobs());
            f.setProxyTargetClass(true);
            f.addAdvice(new CountingAdvice());
            return (TimedJobs) f.getProxy();
        }
    }

    @Test
    void cglibProxiesAreSeenThroughAndCallsGoThroughTheProxy() throws Exception {
        start(TimedConfig.class);
        assertTrue(ctx.getBean("timedJobs").getClass().getName().contains("$$"), "该 bean 应为 CGLIB 代理");

        assertEquals(Arrays.asList("timed.tick"), namesOf(awaitJobs(1)));
        runAndExpect("timed.tick", "tick");
        assertEquals(1, PROXY_HITS.get());
    }

    // ------------------------------------------------------------------ 任务依赖

    public static class DepJobs {
        @JobCenterJob(name = "dep.extract", upstream = "dep.load")
        public String extract() {
            return "extracted";
        }

        @JobCenterJob(name = "dep.fetch", upstream = { "dep.extract", "dep.transform" }, depMode = DepMode.ANY)
        public String fetch() {
            return "fetched";
        }
    }

    @Configuration
    static class DepConfig {
        @Bean
        DepJobs depJobs() {
            return new DepJobs();
        }

        @Bean
        JobDefinition transformJob() {
            return JobDefinition.builder().name("dep.transform").upstream("dep.extract").depMode(DepMode.ANY)
                    .handler(ctx -> "transformed").build();
        }
    }

    @Test
    void upstreamIsReportedWhenDeclaredAndDepModeOnlyWhenAny() throws Exception {
        start(DepConfig.class);

        List<Map<String, Object>> jobs = awaitJobs(3);
        assertEquals(Arrays.asList("dep.extract", "dep.fetch", "dep.transform"), namesOf(jobs));

        Map<String, Object> extract = jobNamed(jobs, "dep.extract");
        assertEquals(List.of("dep.load"), extract.get("upstream"), "注解写法，单个上游");
        assertFalse(extract.containsKey("depMode"), "默认 ALL 不上报：" + extract);

        Map<String, Object> fetch = jobNamed(jobs, "dep.fetch");
        assertEquals(Arrays.asList("dep.extract", "dep.transform"), fetch.get("upstream"), "注解写法，多个上游");
        assertEquals("any", fetch.get("depMode"));

        Map<String, Object> transform = jobNamed(jobs, "dep.transform");
        assertEquals(List.of("dep.extract"), transform.get("upstream"), "JobDefinition 写法");
        assertEquals("any", transform.get("depMode"));

        // 声明了上游的任务照常可以执行
        runAndExpect("dep.fetch", "fetched");
        runAndExpect("dep.transform", "transformed");
    }

    public static class SelfDepJobs {
        @JobCenterJob(name = "bad.self", upstream = "bad.self")
        public String self() {
            return "x";
        }
    }

    @Configuration
    static class SelfDepConfig {
        @Bean
        SelfDepJobs selfDepJobs() {
            return new SelfDepJobs();
        }
    }

    @Test
    void aJobDependingOnItselfFailsStartupSayingWhichJobAndWhy() throws Exception {
        String message = startupFailure(SelfDepConfig.class);
        assertTrue(message.contains("bad.self") && message.contains("SelfDepJobs.self") && message.contains("上游任务不得是任务自己"),
                message);
    }

    // ------------------------------------------------------------------ 懒加载

    public static class LazyJobs {
        static final AtomicInteger CONSTRUCTIONS = new AtomicInteger();

        LazyJobs() {
            CONSTRUCTIONS.incrementAndGet();
        }

        @JobCenterJob(name = "lazy.once")
        public String once() {
            return "made " + CONSTRUCTIONS.get();
        }
    }

    @Configuration
    static class LazyConfig {
        @Bean
        @Lazy
        LazyJobs lazyJobs() {
            return new LazyJobs();
        }
    }

    @Test
    void lazyBeansAreNotCreatedByTheScanOnlyWhenTheirJobRuns() throws Exception {
        LazyJobs.CONSTRUCTIONS.set(0);
        start(LazyConfig.class);

        assertEquals(Arrays.asList("lazy.once"), namesOf(awaitJobs(1)));
        assertEquals(0, LazyJobs.CONSTRUCTIONS.get(), "扫描时不应创建懒加载的 bean");

        runAndExpect("lazy.once", "made 1");
        assertEquals(1, LazyJobs.CONSTRUCTIONS.get());
    }

    // ------------------------------------------------------------------ 启动失败

    public static class DupA {
        @JobCenterJob(name = "same")
        public void go() {
        }
    }

    public static class DupB {
        @JobCenterJob(name = "same")
        public void go() {
        }
    }

    @Configuration
    static class DupConfig {
        @Bean
        DupA dupA() {
            return new DupA();
        }

        @Bean
        DupB dupB() {
            return new DupB();
        }
    }

    @Test
    void twoJobsWithTheSameNameFailStartup() throws Exception {
        String message = startupFailure(DupConfig.class);
        assertTrue(message.contains("重复注册") && message.contains("same"), message);
        assertTrue(message.contains("dupA") && message.contains("dupB"), "应明确指出是哪两个：" + message);
    }

    public static class IntJobs {
        @JobCenterJob(name = "bad.int")
        public int count() {
            return 1;
        }
    }

    public static class HiddenJobs {
        @JobCenterJob(name = "bad.hidden")
        void hidden() {
        }
    }

    public static class StaticJobs {
        @JobCenterJob(name = "bad.static")
        public static void now() {
        }
    }

    public static class ArgJobs {
        @JobCenterJob(name = "bad.args")
        public void two(JobContext a, JobContext b) {
        }
    }

    @Configuration
    static class BadConfig {
        @Bean
        IntJobs intJobs() {
            return new IntJobs();
        }

        @Bean
        HiddenJobs hiddenJobs() {
            return new HiddenJobs();
        }

        @Bean
        StaticJobs staticJobs() {
            return new StaticJobs();
        }

        @Bean
        ArgJobs argJobs() {
            return new ArgJobs();
        }
    }

    @Configuration
    static class IntConfig {
        @Bean
        IntJobs intJobs() {
            return new IntJobs();
        }
    }

    @Configuration
    static class HiddenConfig {
        @Bean
        HiddenJobs hiddenJobs() {
            return new HiddenJobs();
        }
    }

    @Configuration
    static class StaticConfig {
        @Bean
        StaticJobs staticJobs() {
            return new StaticJobs();
        }
    }

    @Configuration
    static class ArgConfig {
        @Bean
        ArgJobs argJobs() {
            return new ArgJobs();
        }
    }

    @Test
    void methodsThatCannotBeJobsFailStartupSayingWhichMethodAndWhy() throws Exception {
        String message = startupFailure(IntConfig.class);
        assertTrue(message.contains("bad.int") && message.contains("IntJobs.count") && message.contains("返回值仅支持 void 或 String"),
                message);

        message = startupFailure(HiddenConfig.class);
        assertTrue(message.contains("bad.hidden") && message.contains("HiddenJobs.hidden") && message.contains("公共"), message);

        message = startupFailure(StaticConfig.class);
        assertTrue(message.contains("bad.static") && message.contains("StaticJobs.now") && message.contains("公共"), message);

        message = startupFailure(ArgConfig.class);
        assertTrue(message.contains("bad.args") && message.contains("ArgJobs.two") && message.contains("JobContext"), message);
    }

    @Test
    void theStarterCanBeSwitchedOff() {
        Map<String, Object> props = baseProps();
        props.put("job-center.enabled", "false");
        // 该配置中包含错误的方法签名：若实际扫描则启动失败
        open(props, BadConfig.class);

        assertTrue(ctx.getBeansOfType(JobCenterExecutor.class).isEmpty(), "关闭时不应存在执行器");
        assertTrue(ctx.containsBean("intJobs"), "业务自身的 bean 照常创建");
    }

    // ------------------------------------------------------------------ 起停

    @Test
    void withoutAServerAddressTheContextStartsButTheExecutorDoesNot() {
        open(baseProps(), PlainConfig.class);
        JobCenterExecutor exe = ctx.getBean(JobCenterExecutor.class);

        assertFalse(exe.isRunning());
        assertEquals(Arrays.asList("cleanup", "plain.full", "plain.hello"), exe.jobNames(), "任务照常注册，只是无法上报");

        IllegalStateException e = assertThrows(IllegalStateException.class, exe::start);
        assertTrue(e.getMessage().contains("job-center.server"), e.getMessage());
    }

    @Test
    void stoppingAndRestartingTheContextStopsAndRestartsTheExecutor() throws Exception {
        start(PlainConfig.class);
        awaitJobs(3);
        JobCenterExecutor exe = ctx.getBean(JobCenterExecutor.class);
        String address = exe.address();
        assertNotNull(address);
        assertTrue(exe.isRunning());

        ctx.stop();
        assertFalse(exe.isRunning());
        assertThrows(IOException.class, () -> dispatchTo(address, "plain.hello", "r-" + UUID.randomUUID()),
                "停止后端口应已关闭");

        int beats = center.count(FakeCenter.HEARTBEAT);
        ctx.start();
        FakeCenter.until("停止后重启，心跳恢复", WAIT, () -> center.count(FakeCenter.HEARTBEAT) > beats);
        assertTrue(exe.isRunning());
        runAndExpect("plain.hello", "hello from PlainJobs");
    }

    public static class SlowJobs {
        static volatile CountDownLatch started = new CountDownLatch(1);

        @JobCenterJob(name = "slow.sleep")
        public String sleep(JobContext ctx) throws InterruptedException {
            started.countDown();
            Thread.sleep(60_000);
            return "done";
        }
    }

    @Configuration
    static class SlowConfig {
        @Bean
        SlowJobs slowJobs() {
            return new SlowJobs();
        }
    }

    @Test
    void closingTheContextCancelsRunningJobsAndReportsThem() throws Exception {
        CountDownLatch started = new CountDownLatch(1);
        SlowJobs.started = started;
        start(SlowConfig.class);
        awaitJobs(1);

        String runId = "r-" + UUID.randomUUID();
        assertEquals("200", dispatch("slow.sleep", runId)[0]);
        assertTrue(started.await(WAIT, TimeUnit.MILLISECONDS), "任务应已开始执行");

        long t0 = System.nanoTime();
        JobCenterExecutor exe = ctx.getBean(JobCenterExecutor.class);
        ctx.close();
        long waitedMs = (System.nanoTime() - t0) / 1_000_000;
        assertTrue(waitedMs < 5_000, "关闭最多等待 shutdown-timeout（1 秒），实际 " + waitedMs + "ms");
        assertFalse(exe.isRunning());

        Map<String, Object> report = awaitReport(runId);
        assertEquals("failed", report.get("status"), String.valueOf(report));
        assertEquals("任务被取消", report.get("error"), String.valueOf(report));
    }

    @Test
    void aJobThatFailsIsReportedWithItsErrorAndTheContextKeepsWorking() throws Exception {
        start(PlainConfig.class, FailingConfig.class);
        awaitJobs(4);

        String runId = "r-" + UUID.randomUUID();
        assertEquals("200", dispatch("failing.boom", runId)[0]);
        Map<String, Object> report = awaitReport(runId);
        assertEquals("failed", report.get("status"), String.valueOf(report));
        assertEquals("IllegalStateException: boom", report.get("error"), String.valueOf(report));
        List<String> messages = FakeCenter.messages(FakeCenter.linesOf(report));
        assertTrue(messages.toString().contains("FailingJobs.boom"), "堆栈应写入日志：" + messages);

        runAndExpect("plain.hello", "hello from PlainJobs");
    }

    public static class FailingJobs {
        @JobCenterJob(name = "failing.boom")
        public String boom(JobContext ctx) {
            ctx.logger().info("即将抛出异常");
            throw new IllegalStateException("boom");
        }
    }

    @Configuration
    static class FailingConfig {
        @Bean
        FailingJobs failingJobs() {
            return new FailingJobs();
        }
    }

    @Test
    void jobsRegisteredByHandAfterStartupAreReportedOnTheNextHeartbeat() throws Exception {
        startWithHeartbeatEvery(1, PlainConfig.class);
        awaitJobs(3);

        JobDefinition late = JobDefinition.builder().name("late.one").handler(ctx -> "late").build();
        ctx.getBean(JobCenterExecutor.class).register(late);

        FakeCenter.awaitValue("新任务出现在心跳里", WAIT, () -> {
            List<FakeCenter.Request> beats = center.requestsTo(FakeCenter.HEARTBEAT);
            return !beats.isEmpty() && namesOf(jobsOf(beats.get(beats.size() - 1))).contains("late.one") ? Boolean.TRUE : null;
        });
        runAndExpect("late.one", "late");
    }
}
