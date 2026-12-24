package io.github.lookfukc.jobcenter;

/**
 * 任务被取消时从 {@link JobContext#throwIfCancelled()} 抛出来的异常。
 * 任务代码不必处理它——执行器拿到它就按「被取消」记结果，不会再算失败原因。
 */
public class JobCancelledException extends RuntimeException {
    private static final long serialVersionUID = 1L;

    public JobCancelledException() {
        super("任务被取消");
    }

    public JobCancelledException(String message) {
        super(message);
    }
}
