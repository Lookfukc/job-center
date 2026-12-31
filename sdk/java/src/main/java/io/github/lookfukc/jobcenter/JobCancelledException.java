package io.github.lookfukc.jobcenter;

/**
 * 任务被取消时由 {@link JobContext#throwIfCancelled()} 抛出的异常。
 * 任务代码无需处理该异常：执行器捕获后按「被取消」记录结果，不再记录失败原因。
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
