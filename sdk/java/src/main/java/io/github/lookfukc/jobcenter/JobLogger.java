package io.github.lookfukc.jobcenter;

/**
 * 任务里写日志用的。每一行都推给调度中心，在控制台里按这次执行看。
 *
 * <p>写法跟 slog 一样：先是消息，后面跟一串「键, 值」。一行推上去长这样：
 * <pre>开始问好 参数=世界 attempt=0</pre>
 * 值里有空格、等号、引号时会被加上引号转义。多行消息（带换行）会拆成多行分别记录。
 */
public interface JobLogger {
    /** 记一行普通日志。 */
    void info(String message, Object... keyValues);

    /** 记一行警告。 */
    void warn(String message, Object... keyValues);

    /** 记一行错误。 */
    void error(String message, Object... keyValues);

    /** 记一行调试日志。 */
    void debug(String message, Object... keyValues);
}
