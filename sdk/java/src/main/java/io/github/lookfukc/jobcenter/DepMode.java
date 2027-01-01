package io.github.lookfukc.jobcenter;

/** 任务依赖的触发条件：声明的上游任务执行成功后，本任务何时触发。 */
public enum DepMode {
    /** 全部上游任务都成功后才触发（默认）。 */
    ALL("all"),
    /** 任一上游任务成功即触发。 */
    ANY("any");

    private final String wire;

    DepMode(String wire) {
        this.wire = wire;
    }

    /** 上报给中心时使用的值 */
    public String wire() {
        return wire;
    }

    /** 按上报给中心的值查找，未找到时返回 null。 */
    public static DepMode fromWire(String wire) {
        for (DepMode d : values()) {
            if (d.wire.equals(wire)) {
                return d;
            }
        }
        return null;
    }
}
