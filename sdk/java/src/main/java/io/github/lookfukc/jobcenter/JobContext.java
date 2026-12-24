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
