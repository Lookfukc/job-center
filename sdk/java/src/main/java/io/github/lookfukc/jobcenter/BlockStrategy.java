package io.github.lookfukc.jobcenter;

/** 阻塞策略：上一次还没跑完，这一次又到点了怎么办。 */
public enum BlockStrategy {
    /** 排队，一个接一个跑（默认）。 */
    SERIAL("serial"),
    /** 丢弃这一次。 */
    DISCARD("discard"),
    /** 终止上一次，跑这一次。 */
    COVER("cover"),
    /**
     * 合并：最多留一次在等。已经有一次在等时，新的触发不另排一条，而是并进那一条，按最新的一次算。
     * 适合「跑一次就把所有积压的处理掉」的任务：连续触发三次，最后只多跑一次。
     */
    MERGE("merge");

    private final String wire;

    BlockStrategy(String wire) {
        this.wire = wire;
    }

    /** 报给中心的写法。 */
    public String wire() {
        return wire;
    }

    /** 按报给中心的写法找，找不到返回 null。 */
    public static BlockStrategy fromWire(String wire) {
        for (BlockStrategy b : values()) {
            if (b.wire.equals(wire)) {
                return b;
            }
        }
        return null;
    }
}
