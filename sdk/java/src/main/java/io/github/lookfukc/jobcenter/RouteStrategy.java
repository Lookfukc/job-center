package io.github.lookfukc.jobcenter;

/** 路由策略：同一个应用有多个执行器时，这次执行交给谁。 */
public enum RouteStrategy {
    /** 总是第一个（默认）。 */
    FIRST("first"),
    /** 轮流。 */
    ROUND("round"),
    /** 第一个不行换下一个。 */
    FAILOVER("failover");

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
