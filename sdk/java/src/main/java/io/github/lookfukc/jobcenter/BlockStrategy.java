package io.github.lookfukc.jobcenter;

/** 阻塞策略：上一次还没跑完，这一次又到点了怎么办。 */
public enum BlockStrategy {
    /** 排队，一个接一个跑（默认）。 */
    SERIAL("serial"),
    /** 丢弃这一次。 */
    DISCARD("discard"),
    /** 终止上一次，跑这一次。 */
    COVER("cover");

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
