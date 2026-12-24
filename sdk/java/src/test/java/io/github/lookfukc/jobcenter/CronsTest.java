package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.Test;

import java.time.DayOfWeek;
import java.time.Duration;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

class CronsTest {

    @Test
    void constants() {
        assertEquals("0 0 * * * *", Crons.HOURLY);
        assertEquals("0 0 0 * * *", Crons.DAILY);
        assertEquals("0 0 0 * * 1", Crons.WEEKLY);
        assertEquals("0 0 0 1 * *", Crons.MONTHLY);
        assertEquals("0 0 0 1 1 *", Crons.YEARLY);
    }

    @Test
    void helpers() {
        assertEquals("@every 600s", Crons.every(10, TimeUnit.MINUTES));
        assertEquals("@every 600s", Crons.every(Duration.ofMinutes(10)));
        assertEquals("@every 3600s", Crons.every(1, TimeUnit.HOURS));
        assertEquals("@every 1s", Crons.every(500, TimeUnit.MILLISECONDS));
        assertEquals("@every 1s", Crons.every(Duration.ofMillis(1500)));

        assertEquals("0 30 * * * *", Crons.hourly(30));
        assertEquals("0 0 * * * *", Crons.hourly(0));
        assertEquals("0 59 * * * *", Crons.hourly(59));

        assertEquals("0 0 3 * * *", Crons.daily(3, 0));
        assertEquals("0 30 3 * * *", Crons.daily(3, 30));

        assertEquals("0 0 18 * * 5", Crons.weekly(DayOfWeek.FRIDAY, 18, 0));
        assertEquals("0 0 0 * * 0", Crons.weekly(DayOfWeek.SUNDAY, 0, 0), "星期日要写成 0");
        assertEquals("0 59 23 * * 6", Crons.weekly(DayOfWeek.SATURDAY, 23, 59));

        assertEquals("0 30 9 1 * *", Crons.monthly(1, 9, 30));
        assertEquals("0 59 23 31 * *", Crons.monthly(31, 23, 59));
    }

    @Test
    void rejectsValuesOutOfRange() {
        assertThrows(IllegalArgumentException.class, () -> Crons.every(0, TimeUnit.MINUTES));
        assertThrows(IllegalArgumentException.class, () -> Crons.every(-1, TimeUnit.SECONDS));
        assertThrows(IllegalArgumentException.class, () -> Crons.every(Duration.ZERO));
        assertThrows(IllegalArgumentException.class, () -> Crons.every(null));
        assertThrows(IllegalArgumentException.class, () -> Crons.hourly(60));
        assertThrows(IllegalArgumentException.class, () -> Crons.hourly(-1));
        assertThrows(IllegalArgumentException.class, () -> Crons.daily(24, 0));
        assertThrows(IllegalArgumentException.class, () -> Crons.daily(3, 60));
        assertThrows(IllegalArgumentException.class, () -> Crons.weekly(null, 1, 0));
        assertThrows(IllegalArgumentException.class, () -> Crons.weekly(DayOfWeek.MONDAY, 24, 0));
        assertThrows(IllegalArgumentException.class, () -> Crons.monthly(0, 1, 0));
        assertThrows(IllegalArgumentException.class, () -> Crons.monthly(32, 1, 0));
        assertThrows(IllegalArgumentException.class, () -> Crons.monthly(1, 1, 60));

        // 错在哪一项、给的是多少，要说清楚
        IllegalArgumentException e = assertThrows(IllegalArgumentException.class, () -> Crons.daily(25, 0));
        assertEquals("小时要在 0–23 之间，给的是 25", e.getMessage());
    }
}
