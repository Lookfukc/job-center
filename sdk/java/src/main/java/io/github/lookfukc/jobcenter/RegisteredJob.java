package io.github.lookfukc.jobcenter;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 已注册并校验过的任务：上报给中心的任务清单（{@link #spec()}）和实际执行的代码（{@link #invoke}）均在此处。
 * 包内可见；外部通过 {@link JobCenterJob} 或 {@link JobDefinition} 注册。
 */
final class RegisteredJob {
    /** 实际执行任务的代码：返回 String（可以为 null）或抛出异常。 */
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
    /** 任务的来源（哪个 bean 的哪个方法、哪个 bean），用于错误信息。 */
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

    /** 从注解创建。source 说明是哪个方法，例如「注解方法 ReportJobs.daily()」。 */
    static RegisteredJob fromAnnotation(JobCenterJob a, Invocation invocation, String source) {
        BlockStrategy block = a.blockStrategy() == null ? BlockStrategy.SERIAL : a.blockStrategy();
        RouteStrategy route = a.routeStrategy() == null ? RouteStrategy.FIRST : a.routeStrategy();
        return create(a.name(), a.title(), a.description(), a.cron(), a.param(), a.timeoutSec(), block, route,
                a.retryCount(), a.retryIntervalSec(), invocation, source);
    }

    /** 从 {@link JobDefinition} bean 创建。source 例如「JobDefinition bean cleanupJob」。 */
    static RegisteredJob fromDefinition(JobDefinition d, String source) {
        if (d == null) {
            throw new IllegalArgumentException("JobDefinition bean 不得为 null（" + source + "）");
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
            throw new IllegalArgumentException(what + "的超时（timeoutSec）须在 0 到 24 小时之间，当前为 " + timeoutSec);
        }
        if (block == null) {
            throw new IllegalArgumentException(what + "的阻塞策略无法识别（可选 serial、discard、cover、merge）");
        }
        if (route == null) {
            throw new IllegalArgumentException(what + "的路由策略无法识别（可选 first、round、failover、shard）");
        }
        if (retryCount < 0 || retryCount > MAX_RETRY_COUNT) {
            throw new IllegalArgumentException(what + "的重试次数（retryCount）须在 0 到 " + MAX_RETRY_COUNT + " 之间，当前为 " + retryCount);
        }
        if (retryIntervalSec < 0 || retryIntervalSec > MAX_RETRY_INTERVAL_SEC) {
            throw new IllegalArgumentException(what + "的重试间隔（retryIntervalSec）须在 0 到 1 小时之间，当前为 " + retryIntervalSec);
        }
        return new RegisteredJob(name, title, description, cron, param, timeoutSec, block, route, retryCount,
                retryIntervalSec, invocation, source);
    }

    private static int codePoints(String s) {
        return s == null ? 0 : s.codePointCount(0, s.length());
    }

    /** 上报给中心的任务清单项，字段顺序固定，空值不上报。 */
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

    /** 调用任务方法，并将返回值转换为字符串。 */
    String invoke(JobContext ctx) throws Throwable {
        Object r = invocation.invoke(ctx);
        return r == null ? "" : r instanceof String ? (String) r : String.valueOf(r);
    }

    @Override
    public String toString() {
        return name;
    }

    /** 任务清单列表，上报心跳时使用；执行器传入前已按名称排序。 */
    static List<Object> specs(List<RegisteredJob> jobs) {
        List<Object> out = new ArrayList<>();
        for (RegisteredJob j : jobs) {
            out.add(j.spec());
        }
        return out;
    }
}
