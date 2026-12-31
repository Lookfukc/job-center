package io.github.lookfukc.jobcenter;

import java.time.DayOfWeek;
import java.time.Duration;
import java.util.concurrent.TimeUnit;

/**
 * 常用的定时表达式。
 *
 * <p>时刻固定的几种以常量提供，可直接写入 {@link JobCenterJob} 的 cron；时刻需要自定义时使用下列方法。
 * 注解中不能使用方法调用，因此这些方法只能用于 {@link JobDefinition} 的写法。返回值均为字符串，与手写定时表达式等价。
 *
 * <pre>{@code
 * @JobCenterJob(name = "report.daily", cron = Crons.DAILY)
 *
 * JobDefinition.builder().name("cleanup").cron(Crons.daily(3, 30))
 * JobDefinition.builder().name("poll").cron(Crons.every(10, TimeUnit.MINUTES))
 * }</pre>
 */
public final class Crons {

    /** 每小时整点。 */
    public static final String HOURLY = "0 0 * * * *";
    /** 每天 0 点。 */
    public static final String DAILY = "0 0 0 * * *";
    /** 每周一 0 点。 */
    public static final String WEEKLY = "0 0 0 * * 1";
    /** 每月 1 号 0 点。 */
    public static final String MONTHLY = "0 0 0 1 * *";
    /** 每年 1 月 1 日 0 点。 */
    public static final String YEARLY = "0 0 0 1 1 *";

    private Crons() {
    }

    /** 按固定间隔执行：{@code every(10, TimeUnit.MINUTES)} 表示每 10 分钟。不足 1 秒的部分舍去，最小 1 秒。 */
    public static String every(long amount, TimeUnit unit) {
        if (amount <= 0) {
            throw new IllegalArgumentException("间隔必须大于 0");
        }
        return "@every " + Math.max(1L, unit.toSeconds(amount)) + "s";
    }

    /** 按固定间隔执行：{@code every(Duration.ofMinutes(10))} 表示每 10 分钟。不足 1 秒的部分舍去，最小 1 秒。 */
    public static String every(Duration interval) {
        if (interval == null || interval.isNegative() || interval.isZero()) {
            throw new IllegalArgumentException("间隔必须大于 0");
        }
        return "@every " + Math.max(1L, interval.getSeconds()) + "s";
    }

    /** 每小时的第 minute 分：{@code hourly(30)} 表示每小时第 30 分。 */
    public static String hourly(int minute) {
        check("分钟", minute, 0, 59);
        return "0 " + minute + " * * * *";
    }

    /** 每天 hour 点 minute 分：{@code daily(3, 0)} 表示每天 3:00。 */
    public static String daily(int hour, int minute) {
        check("小时", hour, 0, 23);
        check("分钟", minute, 0, 59);
        return "0 " + minute + " " + hour + " * * *";
    }

    /** 每周 weekday 的 hour 点 minute 分：{@code weekly(DayOfWeek.FRIDAY, 18, 0)} 表示每周五 18:00。 */
    public static String weekly(DayOfWeek weekday, int hour, int minute) {
        if (weekday == null) {
            throw new IllegalArgumentException("weekday 未指定");
        }
        check("小时", hour, 0, 23);
        check("分钟", minute, 0, 59);
        // 中心的定时表达式中星期日为 0、星期一为 1，依此类推，星期六为 6
        return "0 " + minute + " " + hour + " * * " + (weekday.getValue() % 7);
    }

    /** 每月 day 号的 hour 点 minute 分：{@code monthly(1, 9, 30)} 表示每月 1 号 9:30。指定 31 号时，没有 31 号的月份当月不触发。 */
    public static String monthly(int day, int hour, int minute) {
        check("日", day, 1, 31);
        check("小时", hour, 0, 23);
        check("分钟", minute, 0, 59);
        return "0 " + minute + " " + hour + " " + day + " * *";
    }

    private static void check(String what, int value, int min, int max) {
        if (value < min || value > max) {
            throw new IllegalArgumentException(what + "须在 " + min + "–" + max + " 之间，当前为 " + value);
        }
    }
}
