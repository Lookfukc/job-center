package io.github.lookfukc.jobcenter;

import java.time.Duration;

/**
 * 一个任务的登记信息。声明成 Spring bean（类型是 {@code JobDefinition}）就会被自动收集，不用写注解。
 *
 * <pre>{@code
 * @Bean
 * JobDefinition cleanup() {
 *     return JobDefinition.builder()
 *             .name("cleanup.tmp")
 *             .cron(Crons.daily(3, 30))
 *             .timeout(Duration.ofMinutes(5))
 *             .handler(ctx -> {
 *                 ctx.logger().info("开始清理");
 *                 return "清理完";
 *             })
 *             .build();
 * }
 * }</pre>
 *
 * <p>登记时的校验规则和 {@link JobCenterJob} 一样，不合规直接抛 IllegalArgumentException。
 */
public final class JobDefinition {
    /** 任务方法：拿到上下文，返回结果（可以是 null）或者抛异常。 */
    @FunctionalInterface
    public interface Handler {
        String handle(JobContext ctx) throws Exception;
    }

    private final String name;
    private final String title;
    private final String description;
    private final String cron;
    private final String param;
    private final int timeoutSec;
    private final BlockStrategy blockStrategy;
    private final RouteStrategy routeStrategy;
    private final int retryCount;
    private final int retryIntervalSec;
    private final Handler handler;

    private JobDefinition(Builder b) {
        this.name = b.name;
        this.title = b.title;
        this.description = b.description;
        this.cron = b.cron;
        this.param = b.param;
        this.timeoutSec = b.timeoutSec;
        this.blockStrategy = b.blockStrategy;
        this.routeStrategy = b.routeStrategy;
        this.retryCount = b.retryCount;
        this.retryIntervalSec = b.retryIntervalSec;
        this.handler = b.handler;
    }

    public static Builder builder() {
        return new Builder();
    }

    public String name() {
        return name;
    }

    public String title() {
        return title;
    }

    public String description() {
        return description;
    }

    public String cron() {
        return cron;
    }

    public String param() {
        return param;
    }

    public int timeoutSec() {
        return timeoutSec;
    }

    public BlockStrategy blockStrategy() {
        return blockStrategy;
    }

    public RouteStrategy routeStrategy() {
        return routeStrategy;
    }

    public int retryCount() {
        return retryCount;
    }

    public int retryIntervalSec() {
        return retryIntervalSec;
    }

    public Handler handler() {
        return handler;
    }

    /** 重新起一个 builder，带着现在的值。 */
    public Builder toBuilder() {
        return new Builder(this);
    }

    @Override
    public String toString() {
        return "JobDefinition[" + name + "]";
    }

    /** 不校验就建出来，校验在登记的时候做。 */
    public static final class Builder {
        private String name = "";
        private String title = "";
        private String description = "";
        private String cron = "";
        private String param = "";
        private int timeoutSec;
        private BlockStrategy blockStrategy = BlockStrategy.SERIAL;
        private RouteStrategy routeStrategy = RouteStrategy.FIRST;
        private int retryCount;
        private int retryIntervalSec;
        private Handler handler;

        private Builder() {
        }

        private Builder(JobDefinition d) {
            this.name = d.name;
            this.title = d.title;
            this.description = d.description;
            this.cron = d.cron;
            this.param = d.param;
            this.timeoutSec = d.timeoutSec;
            this.blockStrategy = d.blockStrategy;
            this.routeStrategy = d.routeStrategy;
            this.retryCount = d.retryCount;
            this.retryIntervalSec = d.retryIntervalSec;
            this.handler = d.handler;
        }

        public Builder name(String value) {
            this.name = value;
            return this;
        }

        public Builder title(String value) {
            this.title = value;
            return this;
        }

        public Builder description(String value) {
            this.description = value;
            return this;
        }

        public Builder cron(String value) {
            this.cron = value;
            return this;
        }

        public Builder param(String value) {
            this.param = value;
            return this;
        }

        /** 超时时间，向上取整到秒。 */
        public Builder timeout(Duration value) {
            this.timeoutSec = toSeconds(value);
            return this;
        }

        /** 超时秒数，0 表示不限。 */
        public Builder timeoutSec(int value) {
            this.timeoutSec = value;
            return this;
        }

        public Builder blockStrategy(BlockStrategy value) {
            this.blockStrategy = value == null ? BlockStrategy.SERIAL : value;
            return this;
        }

        public Builder routeStrategy(RouteStrategy value) {
            this.routeStrategy = value == null ? RouteStrategy.FIRST : value;
            return this;
        }

        public Builder retryCount(int value) {
            this.retryCount = value;
            return this;
        }

        /** 重试间隔，向上取整到秒。 */
        public Builder retryInterval(Duration value) {
            this.retryIntervalSec = toSeconds(value);
            return this;
        }

        /** 重试间隔秒数。 */
        public Builder retryIntervalSec(int value) {
            this.retryIntervalSec = value;
            return this;
        }

        public Builder handler(Handler value) {
            this.handler = value;
            return this;
        }

        public JobDefinition build() {
            return new JobDefinition(this);
        }

        private static int toSeconds(Duration d) {
            if (d == null || d.isZero() || d.isNegative()) {
                return 0;
            }
            long nanos = d.toNanos();
            long secs = nanos / 1_000_000_000L;
            return (int) (nanos % 1_000_000_000L == 0 ? secs : secs + 1);
        }
    }
}
