package io.github.lookfukc.jobcenter;

/** 阻塞策略：上一次执行尚未结束时，本次触发如何处理。 */
public enum BlockStrategy {
    /** 排队：依次执行（默认）。 */
    SERIAL("serial"),
    /** 丢弃本次触发。 */
    DISCARD("discard"),
    /** 覆盖：终止上一次执行，执行本次。 */
    COVER("cover"),
    /**
     * 合并：最多保留一次等待中的触发。已有一次在等待时，新的触发不另行排队，而是并入那一次，按最新一次计算。
     * 适用于「执行一次即处理全部积压」的任务：连续触发三次，最终只多执行一次。
     */
    MERGE("merge");

    private final String wire;

    BlockStrategy(String wire) {
        this.wire = wire;
    }

    /** 上报给中心时使用的值。 */
    public String wire() {
        return wire;
    }

    /** 按上报给中心的值查找，未找到时返回 null。 */
    public static BlockStrategy fromWire(String wire) {
        for (BlockStrategy b : values()) {
            if (b.wire.equals(wire)) {
                return b;
            }
        }
        return null;
    }
}
