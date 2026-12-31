package io.github.lookfukc.jobcenter;

/** 路由策略：同一应用有多个执行器时，本次执行分配给哪个实例。 */
public enum RouteStrategy {
    /** 固定第一个（默认）。 */
    FIRST("first"),
    /** 轮询。 */
    ROUND("round"),
    /** 优先下发到最近成功过的实例；自那次成功之后失败过或失联的实例排在其后。 */
    FAILOVER("failover"),
    /**
     * 分片广播：每次触发时，上报了该任务的每个在线实例各执行一次，各带一个分片号，
     * 任务通过 {@link JobContext#shardIndex()} 和 {@link JobContext#shardTotal()} 划分数据。
     */
    SHARD("shard");

    private final String wire;

    RouteStrategy(String wire) {
        this.wire = wire;
    }

    /** 上报给中心时使用的值。 */
    public String wire() {
        return wire;
    }

    /** 按上报给中心的值查找，未找到时返回 null。 */
    public static RouteStrategy fromWire(String wire) {
        for (RouteStrategy r : values()) {
            if (r.wire.equals(wire)) {
                return r;
            }
        }
        return null;
    }
}
