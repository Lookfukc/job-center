package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.Test;
import org.springframework.core.env.MapPropertySource;
import org.springframework.core.env.StandardEnvironment;
import org.springframework.core.env.SystemEnvironmentPropertySource;

import java.time.Duration;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

class JobCenterSettingsTest {

    @Test
    void defaultsWhenNothingIsConfigured() {
        JobCenterSettings s = JobCenterSettings.from(env(Collections.emptyMap()));
        assertTrue(s.enabled());
        assertEquals("", s.server());
        assertEquals("", s.app());
        assertEquals("", s.token());
        assertEquals("", s.bind());
        assertEquals(JobCenterSettings.DEFAULT_PORT, s.port());
        assertEquals("", s.advertise());
        assertEquals("", s.version());
        assertEquals(JobCenterSettings.DEFAULT_SHUTDOWN_TIMEOUT, s.shutdownTimeout());
        assertFalse(s.autoCreate());
        assertEquals("", s.timezone());
        assertEquals(0, s.retentionDays());
        assertEquals("", s.logLevel());
        assertEquals(JobCenterSettings.DEFAULT_MAX_REPORT_BYTES, s.maxReportBytes(), "未配置 max-report-bytes 时为 4 MB");
        assertEquals(1, s.minLevel(), "未配置 log-level 时为 info");
        assertFalse(s.instanceName().isEmpty());
        // 未配置 server：不校验，也不会因缺少应用名、令牌而报错
        assertDoesNotThrow(s::validate);
    }

    @Test
    void readsEveryPropertyAndFallsBackToTheApplicationName() {
        Map<String, Object> props = new LinkedHashMap<>();
        props.put("spring.application.name", "orders");
        props.put("job-center.server", " http://127.0.0.1:8080/// ");
        props.put("job-center.token", " 0123456789abcdef0123456789abcdef ");
        props.put("job-center.port", "0");
        props.put("job-center.bind", "10.0.0.5");
        props.put("job-center.advertise", "10.0.0.5:9701");
        props.put("job-center.instance-name", "orders-1");
        props.put("job-center.version", "1.2.3");
        props.put("job-center.shutdown-timeout", "1m30s");
        props.put("job-center.auto-create", " TRUE ");
        props.put("job-center.timezone", " Asia/Shanghai ");
        props.put("job-center.retention-days", "7");
        props.put("job-center.log-level", "Debug");
        JobCenterSettings s = JobCenterSettings.fromEnvironment(env(props));
        assertEquals("http://127.0.0.1:8080", s.server());
        assertEquals("orders", s.app());
        assertEquals("0123456789abcdef0123456789abcdef", s.token());
        assertEquals(0, s.port());
        assertEquals("10.0.0.5", s.bind());
        assertEquals("10.0.0.5:9701", s.advertise());
        assertEquals("orders-1", s.instanceName());
        assertEquals("1.2.3", s.version());
        assertEquals(Duration.ofSeconds(90), s.shutdownTimeout());
        assertTrue(s.autoCreate());
        assertEquals("Asia/Shanghai", s.timezone());
        assertEquals(7, s.retentionDays());
        assertEquals("debug", s.logLevel());
        assertEquals(0, s.minLevel());
        // job-center.app 优先于 spring.application.name
        Map<String, Object> both = new LinkedHashMap<>(props);
        both.put("job-center.app", "billing");
        assertEquals("billing", JobCenterSettings.from(env(both)).app());
        assertFalse(JobCenterSettings.from(env(both)).toString().contains("0123456789abcdef"), "toString 不包含令牌");
    }

    @Test
    void environmentVariablesMatchThroughSpringsRelaxedRules() {
        StandardEnvironment e = env(Collections.emptyMap());
        Map<String, Object> vars = new LinkedHashMap<>();
        vars.put("JOB_CENTER_SERVER", "http://10.0.0.9:8080");
        vars.put("JOB_CENTER_APP", "billing");
        vars.put("JOB_CENTER_TOKEN", "0123456789abcdef0123456789abcdef");
        vars.put("JOB_CENTER_PORT", "19700");
        vars.put("JOB_CENTER_INSTANCE_NAME", "host-a");
        vars.put("JOB_CENTER_VERSION", "v9");
        vars.put("JOB_CENTER_SHUTDOWN_TIMEOUT", "500ms");
        vars.put("JOB_CENTER_ENABLED", "OFF");
        vars.put("JOB_CENTER_AUTO_CREATE", "on");
        vars.put("JOB_CENTER_TIMEZONE", "Asia/Tokyo");
        vars.put("JOB_CENTER_RETENTION_DAYS", "-1");
        vars.put("JOB_CENTER_LOG_LEVEL", "warn");
        e.getPropertySources().addLast(new SystemEnvironmentPropertySource("env", vars));
        JobCenterSettings s = JobCenterSettings.fromEnvironment(e);
        assertEquals("http://10.0.0.9:8080", s.server());
        assertEquals("billing", s.app());
        assertEquals(19700, s.port());
        assertEquals("host-a", s.instanceName());
        assertEquals("v9", s.version());
        assertEquals(Duration.ofMillis(500), s.shutdownTimeout());
        assertFalse(s.enabled());
        assertTrue(s.autoCreate());
        assertEquals("Asia/Tokyo", s.timezone());
        assertEquals(-1, s.retentionDays());
        assertEquals("warn", s.logLevel());
    }

    @Test
    void appSettingsAreValidatedOnceAServerIsConfigured() {
        IllegalArgumentException tz = assertThrows(IllegalArgumentException.class,
                () -> base().timezone("Mars/Olympus").build().validate());
        assertTrue(tz.getMessage().contains("job-center.timezone") && tz.getMessage().contains("Mars/Olympus"), tz.getMessage());
        assertDoesNotThrow(() -> base().timezone("Asia/Shanghai").build().validate());
        for (int bad : new int[] { -2, 3651 }) {
            IllegalArgumentException e = assertThrows(IllegalArgumentException.class, () -> base().retentionDays(bad).build().validate());
            assertTrue(e.getMessage().contains("job-center.retention-days") && e.getMessage().contains(String.valueOf(bad)), e.getMessage());
        }
        assertDoesNotThrow(() -> base().retentionDays(-1).build().validate());
        assertDoesNotThrow(() -> base().retentionDays(3650).build().validate());
        IllegalArgumentException loud = assertThrows(IllegalArgumentException.class, () -> base().logLevel("loud").build().validate());
        assertTrue(loud.getMessage().contains("job-center.log-level") && loud.getMessage().contains("loud"), loud.getMessage());
        for (String ok : new String[] { "debug", "INFO", "warn", "Error" }) {
            JobCenterSettings s = base().logLevel(ok).build();
            assertDoesNotThrow(s::validate, ok);
            assertEquals(ok.toLowerCase(java.util.Locale.ROOT), s.logLevel(), ok);
        }
        assertEquals(3, base().logLevel("error").build().minLevel());
        // 未配置 server：以下各项不检查
        assertDoesNotThrow(() -> JobCenterSettings.builder().timezone("nowhere").logLevel("loud").retentionDays(-2).build().validate());
    }

    @Test
    void autoCreateAndRetentionDaysThatCannotBeReadFailEvenWithoutAServer() {
        IllegalArgumentException on = assertThrows(IllegalArgumentException.class,
                () -> JobCenterSettings.from(env(Collections.singletonMap("job-center.auto-create", "nope"))));
        assertTrue(on.getMessage().contains("\"nope\""), on.getMessage());
        for (String off : new String[] { "false", "off", "no", "0", "" }) {
            assertFalse(JobCenterSettings.from(env(Collections.singletonMap("job-center.auto-create", off))).autoCreate(), off);
        }
        for (String onValue : new String[] { "true", "TRUE", " on ", "yes", "1" }) {
            assertTrue(JobCenterSettings.from(env(Collections.singletonMap("job-center.auto-create", onValue))).autoCreate(), onValue);
        }
        IllegalArgumentException days = assertThrows(IllegalArgumentException.class,
                () -> JobCenterSettings.from(env(Collections.singletonMap("job-center.retention-days", "seven"))));
        assertTrue(days.getMessage().contains("job-center.retention-days") && days.getMessage().contains("\"seven\""), days.getMessage());
        assertEquals(0, JobCenterSettings.from(env(Collections.singletonMap("job-center.retention-days", " "))).retentionDays());
    }

    @Test
    void maxReportBytesDefaultsToFourMegabytesAndAcceptsUnits() {
        assertEquals(4194304, JobCenterSettings.DEFAULT_MAX_REPORT_BYTES);
        assertEquals(65536, JobCenterSettings.MIN_REPORT_BYTES);
        assertEquals(16777216, JobCenterSettings.MAX_REPORT_BYTES);
        // 未配置、留空或写 0：视为未设置，getter 直接给出默认值
        assertEquals(JobCenterSettings.DEFAULT_MAX_REPORT_BYTES, JobCenterSettings.from(env(Collections.emptyMap())).maxReportBytes());
        for (String unset : new String[] { "", " ", "0", "0MB" }) {
            assertEquals(JobCenterSettings.DEFAULT_MAX_REPORT_BYTES,
                    JobCenterSettings.fromEnvironment(env(Collections.singletonMap("job-center.max-report-bytes", unset))).maxReportBytes(), unset);
        }
        assertEquals(JobCenterSettings.DEFAULT_MAX_REPORT_BYTES, base().build().maxReportBytes());
        assertEquals(JobCenterSettings.DEFAULT_MAX_REPORT_BYTES, base().maxReportBytes("").build().maxReportBytes());
        assertEquals(JobCenterSettings.DEFAULT_MAX_REPORT_BYTES, base().maxReportBytes(0).build().maxReportBytes());
        // 合法写法：纯数字按字节，KB、MB 不区分大小写，允许前后空白、数字与单位之间留空、带小数
        Object[][] ok = { { "65536", 65536 }, { "512KB", 512 << 10 }, { "4MB", 4 << 20 }, { " 8mb ", 8 << 20 }, { "2097152", 2 << 20 },
                { "16MB", 16 << 20 }, { "1.5MB", 3 << 19 }, { "4 MB", 4 << 20 } };
        for (Object[] c : ok) {
            String text = (String) c[0];
            int bytes = (Integer) c[1];
            assertEquals(bytes, JobCenterSettings.from(env(Collections.singletonMap("job-center.max-report-bytes", text))).maxReportBytes(), text);
            assertEquals(bytes, base().maxReportBytes(text).build().maxReportBytes(), text);
            assertEquals(bytes, base().maxReportBytes(bytes).build().maxReportBytes(), text);
            assertDoesNotThrow(() -> JobCenterSettings.fromEnvironment(env(withServer("job-center.max-report-bytes", text))), text);
        }
        // 环境变量 JOB_CENTER_MAX_REPORT_BYTES 同样生效（Spring 的宽松匹配）
        StandardEnvironment e = env(Collections.emptyMap());
        Map<String, Object> vars = new LinkedHashMap<>();
        vars.put("JOB_CENTER_MAX_REPORT_BYTES", "512KB");
        e.getPropertySources().addLast(new SystemEnvironmentPropertySource("env", vars));
        assertEquals(512 << 10, JobCenterSettings.fromEnvironment(e).maxReportBytes());
        // toString 带上生效的值
        assertTrue(base().maxReportBytes("2MB").build().toString().contains("maxReportBytes=" + (2 << 20)));
        assertTrue(base().build().toString().contains("maxReportBytes=4194304"));
    }

    @Test
    void maxReportBytesThatCannotBeReadOrAreOutOfRangeAreRejected() {
        // 写法不对：单位不认识、不是数字、负数、换算后不是整数字节——没有配置 server 也直接报错，报错指出配置项和原文
        for (String bad : new String[] { "4XB", "soon", "-5", "1.5", "0.1KB", "1 MB 2" }) {
            IllegalArgumentException e = assertThrows(IllegalArgumentException.class,
                    () -> JobCenterSettings.from(env(Collections.singletonMap("job-center.max-report-bytes", bad))), bad);
            assertTrue(e.getMessage().contains("job-center.max-report-bytes") && e.getMessage().contains("\"" + bad + "\""), e.getMessage());
            IllegalArgumentException fromBuilder = assertThrows(IllegalArgumentException.class, () -> base().maxReportBytes(bad), bad);
            assertTrue(fromBuilder.getMessage().contains("\"" + bad + "\""), fromBuilder.getMessage());
        }
        // 格式对但超出范围：太小、太大；范围与保留天数一样，配置了 server 才检查
        for (String out : new String[] { "1000", "20000000", "1.5KB", "32MB" }) {
            assertDoesNotThrow(() -> JobCenterSettings.from(env(Collections.singletonMap("job-center.max-report-bytes", out))).validate(),
                    "未配置 server 时不检查范围: " + out);
            IllegalArgumentException e = assertThrows(IllegalArgumentException.class,
                    () -> JobCenterSettings.fromEnvironment(env(withServer("job-center.max-report-bytes", out))), out);
            assertTrue(e.getMessage().contains("job-center.max-report-bytes") && e.getMessage().contains("65536")
                    && e.getMessage().contains("16777216") && e.getMessage().contains(String.valueOf(JobCenterSettings.parseByteSize(out))),
                    e.getMessage());
        }
        for (int bad : new int[] { 1000, 20000000, -1 }) {
            IllegalArgumentException e = assertThrows(IllegalArgumentException.class, () -> base().maxReportBytes(bad).build().validate(),
                    String.valueOf(bad));
            assertTrue(e.getMessage().contains("job-center.max-report-bytes") && e.getMessage().contains(String.valueOf(bad)), e.getMessage());
        }
        assertDoesNotThrow(() -> base().maxReportBytes("64KB").build().validate());
        assertDoesNotThrow(() -> base().maxReportBytes("16MB").build().validate());
    }

    /** 配置了 server、app、token 的 Environment，再加上给定的一项。 */
    private static Map<String, Object> withServer(String key, String value) {
        Map<String, Object> props = new LinkedHashMap<>();
        props.put("job-center.server", "http://127.0.0.1:8080");
        props.put("job-center.app", "demo");
        props.put("job-center.token", "0123456789abcdef0123456789abcdef");
        props.put(key, value);
        return props;
    }

    @Test
    void enabledUnderstandsTheUsualFalseSpellings() {
        for (String off : new String[] { "false", "FALSE", " off ", "no", "NO", "0" }) {
            assertFalse(JobCenterSettings.from(env(Collections.singletonMap("job-center.enabled", off))).enabled(), off);
        }
        for (String on : new String[] { "true", "yes", "on", "1", "anything", "" }) {
            assertTrue(JobCenterSettings.from(env(Collections.singletonMap("job-center.enabled", on))).enabled(), on);
        }
    }

    @Test
    void validationNamesThePropertyThatIsWrong() {
        JobCenterSettings good = base().build();
        assertDoesNotThrow(good::validate);
        assertEquals("http://127.0.0.1:8080", good.server());

        String[][] bad = {
                { "server", "ftp://127.0.0.1", "仅支持 http 或 https" },
                { "server", "http://", "没有主机名" },
                { "server", "http://127.0.0.1:8080?x=1", "查询参数" },
                { "server", "http://127.0.0.1:8080#frag", "片段" },
                { "server", "http://user:pw@127.0.0.1:8080", "用户名密码" },
                { "server", "not a url", "不合法" },
                { "app", "", "应用名未配置" },
                { "app", "订单系统", "应用名" },
                { "token", "", "job-center.token" },
                { "token", "has a space in it 0123456789", "空白字符" },
                { "token", "short-token-12", "长度不足" },
                { "advertise", "localhost", "job-center.advertise" },
                { "advertise", "localhost:99999", "job-center.advertise" } };
        for (String[] c : bad) {
            JobCenterSettings.Builder b = base();
            if ("server".equals(c[0])) {
                b.server(c[1]);
            } else if ("app".equals(c[0])) {
                b.app(c[1]);
            } else if ("token".equals(c[0])) {
                b.token(c[1]);
            } else {
                b.advertise(c[1]);
            }
            IllegalArgumentException e = assertThrows(IllegalArgumentException.class, b.build()::validate, c[1]);
            assertTrue(e.getMessage().contains(c[2]), c[1] + " → " + e.getMessage());
        }
        // 负的时间长度无法解析，在赋值时即报错，不会进入 validate
        IllegalArgumentException negative = assertThrows(IllegalArgumentException.class, () -> {
            base().shutdownTimeout("-5s");
        });
        assertTrue(negative.getMessage().contains("\"-5s\"") && negative.getMessage().contains("无法识别"), negative.getMessage());
        IllegalArgumentException negativeToo = assertThrows(IllegalArgumentException.class,
                base().shutdownTimeout(Duration.ofSeconds(-5)).build()::validate);
        assertTrue(negativeToo.getMessage().contains("负数"), negativeToo.getMessage());
        // 允许为零：关闭时不等待
        assertDoesNotThrow(base().shutdownTimeout("0").build()::validate);
        IllegalArgumentException port = assertThrows(IllegalArgumentException.class, () -> base().port(70000).build().validate());
        assertTrue(port.getMessage().contains("端口"));
        assertThrows(IllegalArgumentException.class, () -> base().port(-1).build().validate());
        // https、[::1] 形式的地址均可
        assertDoesNotThrow(() -> base().server("https://jobs.example.com/prefix").advertise("[::1]:9700").build().validate());
    }

    private static JobCenterSettings.Builder base() {
        return JobCenterSettings.builder().server("http://127.0.0.1:8080").app("demo")
                .token("0123456789abcdef0123456789abcdef");
    }

    @Test
    void valuesThatHaveToBeNumbersFailEvenWithoutAServer() {
        IllegalArgumentException port = assertThrows(IllegalArgumentException.class,
                () -> JobCenterSettings.from(env(Collections.singletonMap("job-center.port", "abc"))));
        assertTrue(port.getMessage().contains("job-center.port"));
        assertThrows(IllegalArgumentException.class,
                () -> JobCenterSettings.from(env(Collections.singletonMap("job-center.shutdown-timeout", "soon"))));
        // 越界的端口仅在配置了 server 时检查
        assertDoesNotThrow(() -> JobCenterSettings.from(env(Collections.singletonMap("job-center.port", "70000"))).validate());
    }

    @Test
    void durationsAcceptEveryDocumentedSpelling() {
        assertEquals(Duration.ofMillis(500), JobCenterSettings.parseDuration("500ms"));
        assertEquals(Duration.ofSeconds(10), JobCenterSettings.parseDuration("10s"));
        assertEquals(Duration.ofSeconds(90), JobCenterSettings.parseDuration("1m30s"));
        assertEquals(Duration.ofHours(2), JobCenterSettings.parseDuration("2h"));
        assertEquals(Duration.ofSeconds(90), JobCenterSettings.parseDuration("90"));
        assertEquals(Duration.ofMillis(1500), JobCenterSettings.parseDuration("1.5s"));
        assertEquals(Duration.ofSeconds(3723), JobCenterSettings.parseDuration(" 1h 2m 3s "));
        assertEquals(Duration.ofSeconds(3723), JobCenterSettings.parseDuration("1h2m3s"));
        assertEquals(Duration.ofSeconds(3723), JobCenterSettings.parseDuration("3600s 123s"));
        for (String bad : new String[] { "", "   ", "soon", "5x", "-5s", "1 s 2", "1..5s", "99999999999999999999h" }) {
            assertThrows(IllegalArgumentException.class, () -> JobCenterSettings.parseDuration(bad), bad);
        }
        assertThrows(IllegalArgumentException.class, () -> JobCenterSettings.parseDuration(null));
    }

    @Test
    void namesAndRunIdsFollowTheWiredRules() {
        for (String ok : new String[] { "a", "report.jobs-2_x", "ABC.123", "sync.orders.v2", "_ready", "-x" }) {
            assertTrue(JobCenterSettings.isValidName(ok), ok);
        }
        for (String bad : new String[] { null, "", "a b", "订单", "a/b", "a..b", ".a", "a.", repeat('a', 64) }) {
            assertFalse(JobCenterSettings.isValidName(bad), String.valueOf(bad));
        }
        assertTrue(JobCenterSettings.isValidName(repeat('a', 63)));
        assertTrue(JobCenterSettings.isValidRunId("r-1_aB9"));
        assertTrue(JobCenterSettings.isValidRunId(repeat('r', 64)));
        for (String bad : new String[] { null, "", "a.b", "a b", repeat('r', 65) }) {
            assertFalse(JobCenterSettings.isValidRunId(bad), String.valueOf(bad));
        }
    }

    private static String repeat(char c, int n) {
        char[] chars = new char[n];
        java.util.Arrays.fill(chars, c);
        return new String(chars);
    }

    @Test
    void blockAndRouteStrategiesRoundTripThroughTheirWireNames() {
        assertEquals("serial", BlockStrategy.SERIAL.wire());
        assertEquals("discard", BlockStrategy.DISCARD.wire());
        assertEquals("cover", BlockStrategy.COVER.wire());
        assertEquals("merge", BlockStrategy.MERGE.wire());
        assertEquals("first", RouteStrategy.FIRST.wire());
        assertEquals("round", RouteStrategy.ROUND.wire());
        assertEquals("failover", RouteStrategy.FAILOVER.wire());
        assertEquals("shard", RouteStrategy.SHARD.wire());
        for (BlockStrategy b : BlockStrategy.values()) {
            assertEquals(b, BlockStrategy.fromWire(b.wire()));
        }
        for (RouteStrategy r : RouteStrategy.values()) {
            assertEquals(r, RouteStrategy.fromWire(r.wire()));
        }
    }

    /** 构造干净的 Environment：不包含操作系统的环境变量和系统属性，仅包含给定配置项。 */
    static StandardEnvironment env(Map<String, Object> props) {
        StandardEnvironment e = new StandardEnvironment();
        e.getPropertySources().remove(StandardEnvironment.SYSTEM_ENVIRONMENT_PROPERTY_SOURCE_NAME);
        e.getPropertySources().remove(StandardEnvironment.SYSTEM_PROPERTIES_PROPERTY_SOURCE_NAME);
        e.getPropertySources().addFirst(new MapPropertySource("test", props));
        return e;
    }
}
