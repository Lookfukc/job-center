package io.github.lookfukc.jobcenter;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 登记过、校验过的一个任务：报给中心的任务清单（{@link #spec()}）和真正去跑的那段代码（{@link #invoke}）都在这。
 * 包内可见，外面用 {@link JobCenterJob} 或 {@link JobDefinition} 登记。
 */
final class RegisteredJob {
    /** 真正执行任务的那段代码：返回 String（可以 null）或者抛异常。 */
    @FunctionalInterface
    interface Invocation {
        Object invoke(JobContext ctx) throws Throwable;
    }

    static final int MAX_TITLE = 127;
    static final int MAX_DESCRIPTION = 2000;
    static final int MAX_CRON = 127;
    static final int MAX_TIMEOUT_SEC = 86400;
    static final int MAX_RETRY_COUNT = 10;
    static final int MAX_RETRY_INTERVAL_SEC = 3600;

    final String name;
    final String title;
    final String description;
    final String cron;
    final String param;
    final int timeoutSec;
    final BlockStrategy blockStrategy;
    final RouteStrategy routeStrategy;
    final int retryCount;
    final int retryIntervalSec;
    final Invocation invocation;
    /** 这个任务从哪来（哪个 bean 的哪个方法、哪个 bean），出错时报错用。 */
    final String source;

    private RegisteredJob(String name, String title, String description, String cron, String param, int timeoutSec,
            BlockStrategy blockStrategy, RouteStrategy routeStrategy, int retryCount, int retryIntervalSec,
            Invocation invocation, String source) {
        this.name = name;
        this.title = title == null ? "" : title;
        this.description = description == null ? "" : description;
        this.cron = cron == null ? "" : cron;
        this.param = param == null ? "" : param;
        this.timeoutSec = timeoutSec;
        this.blockStrategy = blockStrategy;
        this.routeStrategy = routeStrategy;
        this.retryCount = retryCount;
        this.retryIntervalSec = retryIntervalSec;
        this.invocation = invocation;
        this.source = source;
    }

    /** 从注解建。source 写清楚是哪个方法，比如「注解方法 ReportJobs.daily()」。 */
    static RegisteredJob fromAnnotation(JobCenterJob a, Invocation invocation, String source) {
        BlockStrategy block = a.blockStrategy() == null ? BlockStrategy.SERIAL : a.blockStrategy();
        RouteStrategy route = a.routeStrategy() == null ? RouteStrategy.FIRST : a.routeStrategy();
        return create(a.name(), a.title(), a.description(), a.cron(), a.param(), a.timeoutSec(), block, route,
                a.retryCount(), a.retryIntervalSec(), invocation, source);
    }

    /** 从 {@link JobDefinition} bean 建。source 比如「JobDefinition bean cleanupJob」。 */
    static RegisteredJob fromDefinition(JobDefinition d, String source) {
        if (d == null) {
            throw new IllegalArgumentException("JobDefinition bean 不能是 null（" + source + "）");
        }
        return create(d.name(), d.title(), d.description(), d.cron(), d.param(), d.timeoutSec(), d.blockStrategy(),
                d.routeStrategy(), d.retryCount(), d.retryIntervalSec(),
                d.handler() == null ? null : ctx -> d.handler().handle(ctx), source);
    }

    private static RegisteredJob create(String name, String title, String description, String cron, String param,
            int timeoutSec, BlockStrategy block, RouteStrategy route, int retryCount, int retryIntervalSec,
            Invocation invocation, String source) {
        String what = "任务 " + name + "（" + source + "）";
        if (!JobCenterSettings.isValidName(name)) {
            throw new IllegalArgumentException("任务名 \"" + name + "\" 不合法（字母、数字、点、下划线、连字符，1–63 位）");
        }
        if (invocation == null) {
            throw new IllegalArgumentException("任务 " + name + " 没有任务方法（" + source + "）");
        }
        if (codePoints(title) > MAX_TITLE) {
            throw new IllegalArgumentException(what + "的名称（Title）超过 " + MAX_TITLE + " 字");
        }
        if (codePoints(description) > MAX_DESCRIPTION) {
            throw new IllegalArgumentException(what + "的说明（Description）超过 " + MAX_DESCRIPTION + " 字");
        }
        if (codePoints(cron) > MAX_CRON) {
            throw new IllegalArgumentException(what + "的定时表达式超过 " + MAX_CRON + " 字符");
        }
        if (timeoutSec < 0 || timeoutSec > MAX_TIMEOUT_SEC) {
            throw new IllegalArgumentException(what + "的超时（timeoutSec）要在 0 到 24 小时之间，现在是 " + timeoutSec);
        }
        if (block == null) {
            throw new IllegalArgumentException(what + "的阻塞策略不认识（可选 serial、discard、cover、merge）");
        }
        if (route == null) {
            throw new IllegalArgumentException(what + "的路由策略不认识（可选 first、round、failover、shard）");
        }
        if (retryCount < 0 || retryCount > MAX_RETRY_COUNT) {
            throw new IllegalArgumentException(what + "的重试次数（retryCount）要在 0 到 " + MAX_RETRY_COUNT + " 之间，现在是 " + retryCount);
        }
        if (retryIntervalSec < 0 || retryIntervalSec > MAX_RETRY_INTERVAL_SEC) {
            throw new IllegalArgumentException(what + "的重试间隔（retryIntervalSec）要在 0 到 1 小时之间，现在是 " + retryIntervalSec);
        }
        return new RegisteredJob(name, title, description, cron, param, timeoutSec, block, route, retryCount,
                retryIntervalSec, invocation, source);
    }

    private static int codePoints(String s) {
        return s == null ? 0 : s.codePointCount(0, s.length());
    }

    /** 报给中心的任务清单项，字段顺序固定，空的不报。 */
    Map<String, Object> spec() {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("name", name);
        putIfNotEmpty(m, "title", title);
        putIfNotEmpty(m, "description", description);
        putIfNotEmpty(m, "cron", cron);
        putIfNotEmpty(m, "param", param);
        if (timeoutSec > 0) {
            m.put("timeoutSec", timeoutSec);
        }
        m.put("blockStrategy", blockStrategy.wire());
        m.put("routeStrategy", routeStrategy.wire());
        if (retryCount > 0) {
            m.put("retryCount", retryCount);
        }
        if (retryIntervalSec > 0) {
            m.put("retryIntervalSec", retryIntervalSec);
        }
        return m;
    }

    private static void putIfNotEmpty(Map<String, Object> m, String key, String value) {
        if (value != null && !value.isEmpty()) {
            m.put(key, value);
        }
    }

    /** 调任务方法，把返回值变成字符串。 */
    String invoke(JobContext ctx) throws Throwable {
        Object r = invocation.invoke(ctx);
        return r == null ? "" : r instanceof String ? (String) r : String.valueOf(r);
    }

    @Override
    public String toString() {
        return name;
    }

    /** 任务清单按名字排好序，报心跳时用。 */
    static List<Object> specs(List<RegisteredJob> jobs) {
        List<Object> out = new ArrayList<>();
        for (RegisteredJob j : jobs) {
            out.add(j.spec());
        }
        return out;
    }
}
