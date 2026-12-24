package io.github.lookfukc.jobcenter;

import java.time.DayOfWeek;
import java.time.Duration;
import java.util.concurrent.TimeUnit;

/**
 * 常用的时间表。
 *
 * <p>时刻固定的几种是常量，可以直接写进 {@link JobCenterJob} 的 cron；时刻要自己定的用下面的方法。
 * 注解里放不了方法调用，所以方法只能用在 {@link JobDefinition} 的写法里。得到的都是字符串，和手写定时表达式一样。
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

    /** 每隔一段时间跑一次：{@code every(10, TimeUnit.MINUTES)} 是每 10 分钟。不足 1 秒的部分舍去，最少 1 秒。 */
    public static String every(long amount, TimeUnit unit) {
        if (amount <= 0) {
            throw new IllegalArgumentException("间隔要大于 0");
        }
        return "@every " + Math.max(1L, unit.toSeconds(amount)) + "s";
    }

    /** 每隔一段时间跑一次：{@code every(Duration.ofMinutes(10))} 是每 10 分钟。不足 1 秒的部分舍去，最少 1 秒。 */
    public static String every(Duration interval) {
        if (interval == null || interval.isNegative() || interval.isZero()) {
            throw new IllegalArgumentException("间隔要大于 0");
        }
        return "@every " + Math.max(1L, interval.getSeconds()) + "s";
    }

    /** 每小时的第 minute 分：{@code hourly(30)} 是每小时 30 分。 */
    public static String hourly(int minute) {
        check("分钟", minute, 0, 59);
        return "0 " + minute + " * * * *";
    }

    /** 每天 hour 点 minute 分：{@code daily(3, 0)} 是每天 3:00。 */
    public static String daily(int hour, int minute) {
        check("小时", hour, 0, 23);
        check("分钟", minute, 0, 59);
        return "0 " + minute + " " + hour + " * * *";
    }

    /** 每周 weekday 的 hour 点 minute 分：{@code weekly(DayOfWeek.FRIDAY, 18, 0)} 是每周五 18:00。 */
    public static String weekly(DayOfWeek weekday, int hour, int minute) {
        if (weekday == null) {
            throw new IllegalArgumentException("星期没有给");
        }
        check("小时", hour, 0, 23);
        check("分钟", minute, 0, 59);
        // 中心的时间表里星期日是 0、星期一是 1……星期六是 6
        return "0 " + minute + " " + hour + " * * " + (weekday.getValue() % 7);
    }

    /** 每月 day 号的 hour 点 minute 分：{@code monthly(1, 9, 30)} 是每月 1 号 9:30。写 31 号的话，没有 31 号的月份那个月不跑。 */
    public static String monthly(int day, int hour, int minute) {
        check("日", day, 1, 31);
        check("小时", hour, 0, 23);
        check("分钟", minute, 0, 59);
        return "0 " + minute + " " + hour + " " + day + " * *";
    }

    private static void check(String what, int value, int min, int max) {
        if (value < min || value > max) {
            throw new IllegalArgumentException(what + "要在 " + min + "–" + max + " 之间，给的是 " + value);
        }
    }
}
