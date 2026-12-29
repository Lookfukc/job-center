package io.github.lookfukc.jobcenter;

/** 路由策略：同一个应用有多个执行器时，这次执行交给谁。 */
public enum RouteStrategy {
    /** 总是第一个（默认）。 */
    FIRST("first"),
    /** 轮流。 */
    ROUND("round"),
    /** 优先发最近成功过的；自那次成功之后失败过或结果不明的实例靠后。 */
    FAILOVER("failover"),
    /**
     * 分片广播：每次触发，上报了这个任务的在线实例每个跑一份，各带一个分片号，
     * 任务用 {@link JobContext#shardIndex()} 和 {@link JobContext#shardTotal()} 把数据分开。
     */
    SHARD("shard");

    private final String wire;

    RouteStrategy(String wire) {
        this.wire = wire;
    }

    /** 报给中心的写法。 */
    public String wire() {
        return wire;
    }

    /** 按报给中心的写法找，找不到返回 null。 */
    public static RouteStrategy fromWire(String wire) {
        for (RouteStrategy r : values()) {
            if (r.wire.equals(wire)) {
                return r;
            }
        }
        return null;
    }
}
