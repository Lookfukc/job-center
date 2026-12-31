package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.Test;

import java.time.Duration;
import java.time.OffsetDateTime;
import java.util.Arrays;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

class LogFormatTest {

    @Test
    void valuesAreQuotedOnlyWhenNeeded() {
        assertEquals("plain", LogFormat.quote("plain"));
        assertEquals("\"\"", LogFormat.quote(""));
        assertEquals("\"a b\"", LogFormat.quote("a b"));
        assertEquals("\"a=b\"", LogFormat.quote("a=b"));
        assertEquals("\"a\\\"b\"", LogFormat.quote("a\"b"));
        assertEquals("\"a\\\\b\"", LogFormat.quote("a\\b"));
        assertEquals("\"a\\nb\\rc\\td\"", LogFormat.quote("a\nb\rc\td"));
        assertEquals("\"a\\u0001b\\u007f\"", LogFormat.quote("a\u0001b\u007f"));
        assertEquals("\"中 文\"", LogFormat.quote("中 文"), "含空格时才加引号");
        assertEquals("中文", LogFormat.quote("中文"));
    }

    @Test
    void linesPutKeyValuePairsAfterTheMessage() {
        assertEquals("开始", LogFormat.line("开始", null));
        assertEquals("开始", LogFormat.line("开始", new Object[0]));
        assertEquals("处理 订单=42 标记=true 耗时=PT0.25S", LogFormat.line("处理",
                new Object[] { "订单", 42, "标记", true, "耗时", Duration.ofMillis(250) }));
        // 键不是非空字符串的键值对、末尾多出的单个键，均不输出
        assertEquals("处理 a=1", LogFormat.line("处理", new Object[] { "", "x", 7, "y", "a", 1, "落单" }));
        assertEquals("null", LogFormat.valueText(null));
        assertEquals("4.5", LogFormat.valueText(4.5));
        assertEquals("c", LogFormat.valueText('c'));
        assertEquals("ROUND", LogFormat.valueText(RouteStrategy.ROUND));
        assertEquals("\"[a, b]\"", LogFormat.valueText(Arrays.asList("a", "b")));
        assertEquals("\"[1, 2]\"", LogFormat.valueText(new int[] { 1, 2 }));
        assertTrue(LogFormat.valueText(OffsetDateTime.now()).startsWith("20"));
    }

    @Test
    void longTextIsCutOnUtf8Boundaries() {
        assertEquals("", LogFormat.truncateBytes(null, 4));
        assertEquals("abc", LogFormat.truncateBytes("abc", 100));
        assertEquals("中", LogFormat.truncateBytes("中文", 4));
        assertEquals("中文", LogFormat.truncateBytes("中文", 6));
        assertEquals("你", LogFormat.clip("  你好  ", 3));
        assertEquals("", LogFormat.clip("   ", 3));
        StringBuilder big = new StringBuilder();
        for (int i = 0; i < 5000; i++) {
            big.append('字');
        }
        String cut = LogFormat.clip(big.toString(), Run.MAX_LINE_BYTES);
        assertEquals(8190, cut.getBytes(java.nio.charset.StandardCharsets.UTF_8).length);
    }

    @Test
    void errorsAreDescribedBrieflyAndStacksAreWrittenOut() {
        assertEquals("任务被取消", LogFormat.describeError(new JobCancelledException()));
        assertEquals("任务被中断", LogFormat.describeError(new InterruptedException("被中断")));
        assertEquals("IllegalStateException: boom", LogFormat.describeError(new IllegalStateException("boom")));
        assertEquals("IllegalStateException", LogFormat.describeError(new IllegalStateException("  ")));
        assertEquals("NullPointerException", LogFormat.describeError(new NullPointerException()));
        assertEquals("AssertionError: 第一行", LogFormat.describeError(new AssertionError("第一行\n第二行\r\n第三行")));
        assertEquals("任务被取消", LogFormat.describeError(new JobCancelledException("whatever")));
        assertEquals(-1, LogFormat.indexOfLineBreak("abc", 0));
        assertEquals(2, LogFormat.indexOfLineBreak("ab\nc", 0));
        assertEquals(2, LogFormat.indexOfLineBreak("ab\r\nc", 0));
        assertEquals(3, LogFormat.indexOfLineBreak("ab\r\nc", 3), "从 \\n 位置开始查找，返回该位置");
        // 换行符随平台而异（Windows 上为 \r\n），记录日志时按行拆分并去掉行尾的 \r
        String stack = LogFormat.stackTrace(new IllegalStateException("x")).replace("\r\n", "\n");
        assertTrue(stack.startsWith("java.lang.IllegalStateException: x\n"));
        assertTrue(stack.contains("LogFormatTest"));
        OffsetDateTime.parse(LogFormat.now());
        OffsetDateTime.parse(LogFormat.format(java.time.Instant.EPOCH));
    }
}
