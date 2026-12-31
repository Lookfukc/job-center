package io.github.lookfukc.jobcenter;

/**
 * 任务代码使用的日志接口。每一行日志都推送给调度中心，在控制台中按本次执行查看。
 *
 * <p>写法为先消息，后跟若干「键, 值」对。一行日志的格式如下：
 * <pre>开始问好 参数=世界 attempt=0</pre>
 * 值中含空格、等号或引号时加引号并转义。含换行的消息拆成多行分别记录。
 */
public interface JobLogger {
    /** 记录一行 info 日志。 */
    void info(String message, Object... keyValues);

    /** 记录一行 warn 日志。 */
    void warn(String message, Object... keyValues);

    /** 记录一行 error 日志。 */
    void error(String message, Object... keyValues);

    /** 记录一行 debug 日志。 */
    void debug(String message, Object... keyValues);
}
