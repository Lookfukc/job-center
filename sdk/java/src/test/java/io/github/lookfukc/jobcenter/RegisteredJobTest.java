package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.Test;

import java.lang.reflect.Method;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** 注册信息：两种写法的默认值、上报给中心的清单、注册时的校验。 */
class RegisteredJobTest {

    static class Annotated {
        @JobCenterJob(name = "annotated")
        public String run(JobContext ctx) {
            return "x";
        }
    }

    static class Dependent {
        @JobCenterJob(name = "annotated.load", upstream = { "annotated", "annotated.clean" }, depMode = DepMode.ANY)
        public String run() {
            return "x";
        }
    }

    static class SelfDependent {
        @JobCenterJob(name = "annotated.self", upstream = "annotated.self")
        public String run() {
            return "x";
        }
    }

    private static JobDefinition.Builder def(String name) {
        return JobDefinition.builder().name(name).handler(ctx -> "done");
    }

    private static String repeat(char c, int n) {
        char[] chars = new char[n];
        Arrays.fill(chars, c);
        return new String(chars);
    }

    @Test
    void annotationAndDefinitionStartFromTheSameDefaults() throws Exception {
        Method method = Annotated.class.getMethod("run", JobContext.class);
        RegisteredJob a = RegisteredJob.fromAnnotation(method.getAnnotation(JobCenterJob.class), ctx -> "x",
                "注解方法 Annotated.run()");
        RegisteredJob d = RegisteredJob.fromDefinition(def("annotated").build(), "JobDefinition bean x");
        assertEquals(a.spec(), d.spec());
        assertArrayEquals(new String[] { "name", "blockStrategy", "routeStrategy" }, new ArrayList<>(d.spec().keySet()).toArray());
        assertEquals("annotated", d.toString());
        assertEquals("", d.title);
        assertEquals(0, d.timeoutSec);
        // 未设置 handler 的 JobDefinition：注册时即报错，不会延迟到执行时
        IllegalArgumentException e = assertThrows(IllegalArgumentException.class,
                () -> RegisteredJob.fromDefinition(JobDefinition.builder().name("nohandler").build(), "JobDefinition bean nohandler"));
        assertTrue(e.getMessage().contains("没有任务方法"), e.getMessage());
        assertThrows(IllegalArgumentException.class, () -> RegisteredJob.fromDefinition(null, "x"));
    }

    @Test
    void theSpecCarriesEverythingThatWasSetAndNothingThatWasNot() {
        JobDefinition full = def("cleanup.tmp").title("清理临时文件").description("删 7 天前的临时文件").cron("0 30 3 * * *")
                .param("days=7").timeout(Duration.ofMillis(90_500)).blockStrategy(BlockStrategy.COVER)
                .routeStrategy(RouteStrategy.FAILOVER).retryCount(3).retryInterval(Duration.ofSeconds(45)).build();
        Map<String, Object> spec = RegisteredJob.fromDefinition(full, "测试").spec();
        assertArrayEquals(new String[] { "name", "title", "description", "cron", "param", "timeoutSec", "blockStrategy",
                "routeStrategy", "retryCount", "retryIntervalSec" }, spec.keySet().toArray());
        assertEquals("cleanup.tmp", spec.get("name"));
        assertEquals("清理临时文件", spec.get("title"));
        assertEquals("删 7 天前的临时文件", spec.get("description"));
        assertEquals("0 30 3 * * *", spec.get("cron"));
        assertEquals("days=7", spec.get("param"));
        assertEquals(91, spec.get("timeoutSec"), "超时向上取整到秒");
        assertEquals("cover", spec.get("blockStrategy"));
        assertEquals("failover", spec.get("routeStrategy"));
        assertEquals(3, spec.get("retryCount"));
        assertEquals(45, spec.get("retryIntervalSec"));
    }

    @Test
    void durationsRoundUpToWholeSecondsAndZeroOrNegativeMeansZero() {
        JobDefinition d = def("d").timeout(Duration.ofNanos(1)).retryInterval(Duration.ofMillis(2500))
                .timeoutSec(120).retryIntervalSec(30).build();
        assertEquals(120, d.timeoutSec(), "后设置的值覆盖先设置的");
        assertEquals(30, d.retryIntervalSec());
        assertEquals(1, def("a").timeout(Duration.ofNanos(1)).build().timeoutSec());
        assertEquals(1, def("b").retryInterval(Duration.ofNanos(1)).build().retryIntervalSec());
        assertEquals(3, def("b").retryInterval(Duration.ofMillis(2500)).build().retryIntervalSec(), "2.5 秒视为 3 秒");
        assertEquals(2, def("c").timeout(Duration.ofMillis(2000)).build().timeoutSec(), "正好 2 秒时为 2");
    }

    @Test
    void toBuilderCopiesEveryFieldAndNullStrategiesFallBackToTheDefaults() throws Exception {
        JobDefinition full = def("cleanup.tmp").title("t").description("d").cron("c").param("p").timeoutSec(9)
                .blockStrategy(BlockStrategy.COVER).routeStrategy(RouteStrategy.ROUND).retryCount(2).retryIntervalSec(7)
                .upstream("cleanup.a", "cleanup.b").depMode(DepMode.ANY).handler(ctx -> "h").build();
        JobDefinition copy = full.toBuilder().build();
        assertEquals(full.toString(), copy.toString());
        assertEquals("t", copy.title());
        assertEquals("d", copy.description());
        assertEquals("c", copy.cron());
        assertEquals("p", copy.param());
        assertEquals(9, copy.timeoutSec());
        assertEquals(BlockStrategy.COVER, copy.blockStrategy());
        assertEquals(RouteStrategy.ROUND, copy.routeStrategy());
        assertEquals(2, copy.retryCount());
        assertEquals(7, copy.retryIntervalSec());
        assertEquals(Arrays.asList("cleanup.a", "cleanup.b"), copy.upstream());
        assertEquals(DepMode.ANY, copy.depMode());
        assertEquals("h", copy.handler().handle(null));
        JobDefinition nulled = def("n").blockStrategy(null).routeStrategy(null).depMode(null).handler(null)
                .upstream((String[]) null).build();
        assertEquals(BlockStrategy.SERIAL, nulled.blockStrategy());
        assertEquals(RouteStrategy.FIRST, nulled.routeStrategy());
        assertEquals(DepMode.ALL, nulled.depMode());
        assertTrue(nulled.upstream().isEmpty());
        assertTrue(def("z").upstream().build().upstream().isEmpty());
        assertEquals(0, def("z").timeout(Duration.ZERO).retryInterval(Duration.ofSeconds(-5)).build().retryIntervalSec());
        assertEquals(0, def("z").timeout(null).build().timeoutSec());
    }

    @Test
    void upstreamIsReportedOnlyWhenSetAndDepModeOnlyWhenAny() throws Exception {
        // 默认值：没有上游、全部成功后触发，两项都不上报（注解与 JobDefinition 一致）
        Method method = Annotated.class.getMethod("run", JobContext.class);
        RegisteredJob plain = RegisteredJob.fromAnnotation(method.getAnnotation(JobCenterJob.class), ctx -> "x", "注解方法 Annotated.run()");
        assertEquals(Arrays.asList("name", "blockStrategy", "routeStrategy"), new ArrayList<>(plain.spec().keySet()));
        assertTrue(plain.upstream.isEmpty());
        assertEquals(DepMode.ALL, plain.depMode);
        assertEquals(plain.spec(), RegisteredJob.fromDefinition(def("annotated").build(), "x").spec());

        JobDefinition all = def("report.weekly").upstream("report.daily", "report.hourly").build();
        Map<String, Object> spec = RegisteredJob.fromDefinition(all, "测试").spec();
        assertEquals(Arrays.asList("name", "blockStrategy", "routeStrategy", "upstream"), new ArrayList<>(spec.keySet()));
        assertEquals(Arrays.asList("report.daily", "report.hourly"), spec.get("upstream"));
        assertFalse(spec.containsKey("depMode"), "all 是默认值，不上报：" + spec);

        Map<String, Object> any = RegisteredJob.fromDefinition(def("report.notify").upstream("report.weekly").depMode(DepMode.ANY).build(), "测试").spec();
        assertEquals(Arrays.asList("name", "blockStrategy", "routeStrategy", "upstream", "depMode"), new ArrayList<>(any.keySet()));
        assertEquals("any", any.get("depMode"));

        Method dep = Dependent.class.getMethod("run");
        Map<String, Object> fromAnnotation = RegisteredJob.fromAnnotation(dep.getAnnotation(JobCenterJob.class), ctx -> "x", "注解方法 Dependent.run()").spec();
        assertEquals(Arrays.asList("annotated", "annotated.clean"), fromAnnotation.get("upstream"));
        assertEquals("any", fromAnnotation.get("depMode"));
        assertEquals(any.keySet(), fromAnnotation.keySet());
    }

    @Test
    void upstreamNamesAreCheckedWhenRegistered() throws Exception {
        String[] twenty = new String[20];
        for (int i = 0; i < twenty.length; i++) {
            twenty[i] = "up." + i;
        }
        RegisteredJob ok = RegisteredJob.fromDefinition(def("ok").upstream(twenty).build(), "测试");
        assertEquals(Arrays.asList(twenty), ok.upstream);
        String[] tooMany = Arrays.copyOf(twenty, 21);
        tooMany[20] = "up.20";
        Object[][] bad = { { def("ok").upstream("bad name"), "第 1 个上游任务 \"bad name\" 不合法" },
                { def("ok").upstream("fine", ""), "第 2 个上游任务 \"\" 不合法" },
                { def("ok").upstream("fine", null), "第 2 个上游任务 \"null\" 不合法" },
                { def("self").upstream("other", "self"), "上游任务不得是任务自己" },
                { def("ok").upstream("a", "b", "a"), "上游任务重复：a" },
                { def("ok").upstream(tooMany), "上游任务（upstream）最多 20 个，当前为 21" } };
        for (Object[] c : bad) {
            IllegalArgumentException e = assertThrows(IllegalArgumentException.class,
                    () -> RegisteredJob.fromDefinition(((JobDefinition.Builder) c[0]).build(), "JobDefinition bean mine"), String.valueOf(c[1]));
            assertTrue(e.getMessage().contains((String) c[1]), c[1] + " → " + e.getMessage());
            assertTrue(e.getMessage().contains("任务 " + ((JobDefinition.Builder) c[0]).build().name() + "（JobDefinition bean mine）"),
                    "应指出是哪个任务、来自哪里：" + e.getMessage());
        }
        // 注解写法走同一套校验，错误信息指出是哪个方法
        IllegalArgumentException e = assertThrows(IllegalArgumentException.class, () -> RegisteredJob.fromAnnotation(
                SelfDependent.class.getMethod("run").getAnnotation(JobCenterJob.class), ctx -> "x", "注解方法 SelfDependent.run()"));
        assertTrue(e.getMessage().contains("任务 annotated.self（注解方法 SelfDependent.run()）") && e.getMessage().contains("上游任务不得是任务自己"),
                e.getMessage());
    }

    @Test
    void everyFieldIsCheckedAgainstTheCentersLimitsWhenRegistered() {
        RegisteredJob ok = RegisteredJob.fromDefinition(def(repeat('a', 63)).title(repeat('t', 127))
                .description(repeat('d', 2000)).cron(repeat('c', 127)).timeoutSec(86400).retryCount(10)
                .retryIntervalSec(3600).build(), "测试");
        assertEquals(repeat('t', 127), ok.title);
        Object[][] bad = { { def(repeat('a', 64)), "任务名" }, { def("bad name"), "任务名" }, { def("任务"), "任务名" },
                { def(""), "任务名" }, { def(null), "任务名" }, { def("ok").title(repeat('t', 128)), "Title" },
                { def("ok").description(repeat('d', 2001)), "Description" }, { def("ok").cron(repeat('c', 128)), "定时表达式" },
                { def("ok").timeoutSec(-1), "超时" }, { def("ok").timeoutSec(86401), "超时" },
                { def("ok").retryCount(11), "重试次数" }, { def("ok").retryCount(-1), "重试次数" },
                { def("ok").retryIntervalSec(3601), "重试间隔" }, { def("ok").retryIntervalSec(-1), "重试间隔" } };
        for (Object[] c : bad) {
            IllegalArgumentException e = assertThrows(IllegalArgumentException.class,
                    () -> RegisteredJob.fromDefinition(((JobDefinition.Builder) c[0]).build(), "测试"), String.valueOf(c[1]));
            assertTrue(e.getMessage().contains((String) c[1]), c[1] + " → " + e.getMessage());
        }
        // 汉字按字符计数，不按字节计数
        assertEquals(repeat('字', 127), RegisteredJob.fromDefinition(def("han").title(repeat('字', 127)).build(), "测试").title);
        // 校验信息包含来源，便于定位错误
        IllegalArgumentException where = assertThrows(IllegalArgumentException.class,
                () -> RegisteredJob.fromDefinition(def("ok").retryCount(99).build(), "JobDefinition bean mine"));
        assertTrue(where.getMessage().contains("JobDefinition bean mine"), where.getMessage());
    }

    @Test
    void specsKeepTheGivenOrderAndInvokingTurnsTheReturnValueIntoText() throws Throwable {
        RegisteredJob b = RegisteredJob.fromDefinition(def("b").handler(ctx -> "b:" + ctx.param()).build(), "b");
        RegisteredJob a = RegisteredJob.fromDefinition(def("a").handler(ctx -> null).build(), "a");
        // 顺序由调用方决定（执行器中按名称排序后传入），此处按原顺序输出
        List<Object> specs = RegisteredJob.specs(Arrays.asList(b, a));
        assertEquals("b", ((Map<?, ?>) specs.get(0)).get("name"));
        assertEquals("a", ((Map<?, ?>) specs.get(1)).get("name"));
        JobContext context = new Run("r", "demo", b, "b", "p", 0, 0).ctx;
        assertEquals("b:p", b.invoke(context));
        assertEquals("", a.invoke(context));
        // 任务方法抛出的异常直接传递，不包装
        RegisteredJob boom = RegisteredJob.fromDefinition(def("boom").handler(ctx -> {
            throw new IllegalStateException("boom");
        }).build(), "boom");
        IllegalStateException e = assertThrows(IllegalStateException.class, () -> boom.invoke(context));
        assertEquals("boom", e.getMessage());
    }
}
