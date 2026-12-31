package io.github.lookfukc.jobcenter;

/**
 * 任务方法执行时获得的上下文。
 *
 * <p>取消（超时或被终止）时，执行器会 {@link Thread#interrupt() 中断}任务所在的线程，并将 {@link #isCancelled()} 置为 true。
 * 因此任务中的等待必须可被中断（使用 {@link Thread#sleep}、可中断的阻塞队列、{@code await()} 等），
 * 或在循环中定期调用 {@link #throwIfCancelled()}；纯计算任务若不检查取消状态，超时后结果不被采纳，线程需待计算结束后才停止。
 */
public interface JobContext {
    /** 任务名。 */
    String jobName();

    /** 本次执行的参数。 */
    String param();

    /** 第几次尝试，0 表示第一次。 */
    int attempt();

    /**
     * 分片广播时为第几片，从 0 起；非分片广播的执行为 0。
     *
     * <p>实例上线、下线后，下一次触发按当时的实例数重新分片，因此每次执行都应重新获取，不应缓存。
     * 某一片失败后的重试仍使用同一片。
     */
    int shardIndex();

    /**
     * 分片广播时本次分成的片数（即触发时在线、上报了该任务的实例数）；非分片广播的执行为 0。
     * 任务按 {@code 序号 % shardTotal() == shardIndex()} 筛选属于本片的数据。
     */
    int shardTotal();

    /** 中心生成的本次执行 id。 */
    String runId();

    /** 本次执行的日志器。 */
    JobLogger logger();

    /** 本次执行是否已被取消（超时、被终止或执行器关闭）。 */
    boolean isCancelled();

    /** 已取消时抛出 {@link JobCancelledException}，使任务尽快退出。 */
    void throwIfCancelled() throws JobCancelledException;

    /** 超时时间点（毫秒时间戳），无超时为 0。 */
    long deadlineMillis();
}
