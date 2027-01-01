package io.github.lookfukc.jobcenter;

import java.lang.annotation.Documented;
import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;

/**
 * 标注在 Spring bean 的公共方法上，该方法即成为一个任务。启动时自动扫描并上报给调度中心，无需另外注册。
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
 * <p>方法可以返回 {@code void} 或 {@code String}（返回值即执行结果），参数可以为空或一个 {@link JobContext}，
 * 可以抛出受检异常。方法所在的 bean 被代理（JDK 动态代理或 CGLIB）时同样能被扫描到，调用时经过代理，
 * 因此事务等通知仍然生效。
 */
@Documented
@Retention(RetentionPolicy.RUNTIME)
@Target(ElementType.METHOD)
public @interface JobCenterJob {
    /** 任务名，必填：字母、数字、点、下划线、连字符，1–63 位，点不能连续出现或放在首尾。 */
    String name();

    /** 显示名 */
    String title() default "";

    /** 说明 */
    String description() default "";

    /** 定时表达式（6 位，带秒），空表示仅支持手动执行。 */
    String cron() default "";

    /** 默认参数 */
    String param() default "";

    /** 超时秒数，0 表示不限，最大 86400。 */
    int timeoutSec() default 0;

    /** 阻塞策略，默认排队。 */
    BlockStrategy blockStrategy() default BlockStrategy.SERIAL;

    /** 路由策略，默认固定第一个。 */
    RouteStrategy routeStrategy() default RouteStrategy.FIRST;

    /** 失败重试次数，0–10。 */
    int retryCount() default 0;

    /** 重试间隔秒数，0–3600。 */
    int retryIntervalSec() default 0;

    /** 上游任务：同一应用内的任务名，最多 20 个，不能是任务自己。全部上游成功后（或任一成功后，见 depMode）才触发本任务。 */
    String[] upstream() default {};

    /** 任务依赖的触发条件，默认全部上游成功后才触发。 */
    DepMode depMode() default DepMode.ALL;
}
