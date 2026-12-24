package io.github.lookfukc.jobcenter;

import java.lang.annotation.Documented;
import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;

/**
 * 标在 Spring bean 的公共方法上，这个方法就是一个任务。启动时自动扫出来报给调度中心，不用另外注册。
 *
 * <pre>{@code
 * @Component
 * public class ReportJobs {
 *     @JobCenterJob(name = "report.daily", title = "日报", cron = "0 0 2 * * *", timeoutSec = 600)
 *     public String daily(JobContext ctx) {
 *         ctx.logger().info("开始生成", "日期", LocalDate.now());
 *         return "ok";
 *     }
 * }
 * }</pre>
 *
 * <p>方法可以是 {@code void} 或返回 {@code String}（返回值就是执行结果），参数可以是空或者一个 {@link JobContext}，
 * 可以抛受检异常。方法所在的 bean 被代理（JDK 动态代理或 CGLIB）也能找到，调用时会走代理，所以事务这类通知照样生效。
 */
@Documented
@Retention(RetentionPolicy.RUNTIME)
@Target(ElementType.METHOD)
public @interface JobCenterJob {
    /** 任务名，必填：字母、数字、点、下划线、连字符，1–63 位。 */
    String name();

    /** 显示名。 */
    String title() default "";

    /** 说明。 */
    String description() default "";

    /** 定时表达式（6 位，带秒）。空表示只能手工触发。 */
    String cron() default "";

    /** 默认参数。 */
    String param() default "";

    /** 超时秒数，0 表示不限，最大 86400。 */
    int timeoutSec() default 0;

    /** 阻塞策略，默认排队。 */
    BlockStrategy blockStrategy() default BlockStrategy.SERIAL;

    /** 路由策略，默认第一个。 */
    RouteStrategy routeStrategy() default RouteStrategy.FIRST;

    /** 失败重试次数，0–10。 */
    int retryCount() default 0;

    /** 重试间隔秒数，0–3600。 */
    int retryIntervalSec() default 0;
}
