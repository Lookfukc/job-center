package io.github.lookfukc.jobcenter;

/**
 * 任务方法执行时拿到的上下文。
 *
 * <p>取消（超时或被终止）时执行器会 {@link Thread#interrupt() 打断}任务所在的线程，并把 {@link #isCancelled()} 置为 true。
 * 所以任务里的等待要能被打断（用 {@link Thread#sleep}、可中断的阻塞队列、{@code await()} 这类），
 * 或者在循环里时不时调一下 {@link #throwIfCancelled()}；纯计算不检查取消的话，超时后结果不会被采纳，但线程要等它自己跑完。
 */
public interface JobContext {
    /** 任务名。 */
    String jobName();

    /** 这次执行的参数。 */
    String param();

    /** 第几次尝试，0 是第一次。 */
    int attempt();

    /**
     * 分片广播时这是第几片，从 0 起；不是分片广播的执行是 0。
     *
     * <p>实例上线、下线之后，下一次触发按当时的实例数重新分片，所以每次执行都要重新取，不要存起来。
     * 某一片失败后的重试还是同一片。
     */
    int shardIndex();

    /**
     * 分片广播时这次分成了几片（也就是触发时在线、上报了这个任务的实例数）；不是分片广播的执行是 0。
     * 任务按 {@code 序号 % shardTotal() == shardIndex()} 挑出落在自己这一片上的数据。
     */
    int shardTotal();

    /** 中心生成的这次执行 id。 */
    String runId();

    /** 这次执行的日志器。 */
    JobLogger logger();

    /** 这次执行是否已被取消（超时、被终止或执行器关闭）。 */
    boolean isCancelled();

    /** 被取消了就抛 {@link JobCancelledException}，让任务尽快退出。 */
    void throwIfCancelled() throws JobCancelledException;

    /** 超时的时间点（毫秒时间戳），没有超时就是 0。 */
    long deadlineMillis();
}
