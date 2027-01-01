package io.github.lookfukc.jobcenter;

import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

/**
 * 一个任务的注册信息：声明为 Spring bean（类型为 {@code JobDefinition}）后自动收集，无需标注注解。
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
 *                 return "清理完成";
 *             })
 *             .build();
 * }
 * }</pre>
 *
 * <p>注册时的校验规则与 {@link JobCenterJob} 相同，不符合规则时直接抛出 IllegalArgumentException。
 */
public final class JobDefinition {
    /** 任务方法：接收上下文，返回结果（可以为 null）或抛出异常。 */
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
    private final List<String> upstream;
    private final DepMode depMode;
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
        this.upstream = b.upstream;
        this.depMode = b.depMode;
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

    /** 上游任务名（同一应用内），没有时为空列表。 */
    public List<String> upstream() {
        return upstream;
    }

    /** 任务依赖的触发条件，没有设置时为 {@link DepMode#ALL}。 */
    public DepMode depMode() {
        return depMode;
    }

    public Handler handler() {
        return handler;
    }

    /** 基于当前值创建一个新的 builder。 */
    public Builder toBuilder() {
        return new Builder(this);
    }

    @Override
    public String toString() {
        return "JobDefinition[" + name + "]";
    }

    /** 创建对象时不校验，校验在注册时进行。 */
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
        private List<String> upstream = Collections.emptyList();
        private DepMode depMode = DepMode.ALL;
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
            this.upstream = d.upstream;
            this.depMode = d.depMode;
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

        /** 重试间隔秒数 */
        public Builder retryIntervalSec(int value) {
            this.retryIntervalSec = value;
            return this;
        }

        /** 上游任务（同一应用内的任务名），全部成功后（或任一成功后，见 {@link #depMode}）才触发本任务。传入 null 等同于没有上游。 */
        public Builder upstream(String... names) {
            this.upstream = names == null ? Collections.<String>emptyList()
                    : Collections.unmodifiableList(new ArrayList<>(Arrays.asList(names)));
            return this;
        }

        /** 任务依赖的触发条件，null 表示全部上游成功后才触发。 */
        public Builder depMode(DepMode value) {
            this.depMode = value == null ? DepMode.ALL : value;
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
