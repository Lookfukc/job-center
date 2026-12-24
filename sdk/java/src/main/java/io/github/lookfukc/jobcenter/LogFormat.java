package io.github.lookfukc.jobcenter;

import java.io.PrintWriter;
import java.io.StringWriter;
import java.lang.reflect.Array;
import java.time.Duration;
import java.time.Instant;
import java.time.OffsetDateTime;
import java.time.format.DateTimeFormatter;
import java.time.temporal.TemporalAccessor;
import java.util.Arrays;
import java.util.List;

/** 日志行的格式化：时间、键值对、截断、引号，还有把异常变成一行能读的文字。 */
final class LogFormat {
    private static final DateTimeFormatter RFC3339 = DateTimeFormatter.ISO_OFFSET_DATE_TIME;

    private LogFormat() {
    }

    /** 当前时间，RFC 3339 写法（带毫秒精度和时区），和中心对得上。 */
    static String now() {
        return RFC3339.format(OffsetDateTime.now());
    }

    static String format(Instant t) {
        return DateTimeFormatter.ISO_OFFSET_DATE_TIME.format(t.atOffset(OffsetDateTime.now().getOffset()));
    }

    /**
     * 把「消息 + 键值对」拼成一行：消息后面跟一个空格，然后是 k=v，v 之间也用空格隔开。
     * 值的写法见 {@link #quote}；键为空、键不是字符串、多出来的孤零零一个键，都不写。
     */
    static String line(String message, Object[] kv) {
        StringBuilder b = new StringBuilder(message);
        if (kv == null) {
            return b.toString();
        }
        for (int i = 0; i + 1 < kv.length; i += 2) {
            Object key = kv[i];
            if (!(key instanceof String) || ((String) key).isEmpty()) {
                continue;
            }
            b.append(' ').append((String) key).append('=').append(valueText(kv[i + 1]));
        }
        return b.toString();
    }

    /** 值的写法：字符串加引号（必要时），数字和布尔原样，时间按 RFC 3339 加引号，别的 toString 后再加引号。 */
    static String valueText(Object v) {
        if (v == null) {
            return "null";
        }
        if (v instanceof String) {
            return quote((String) v);
        }
        if (v instanceof Boolean || v instanceof Integer || v instanceof Long || v instanceof Short || v instanceof Byte) {
            return v.toString();
        }
        if (v instanceof Float || v instanceof Double) {
            return v.toString();
        }
        if (v instanceof Character) {
            return quote(v.toString());
        }
        if (v instanceof Duration) {
            return quote(v.toString());
        }
        if (v instanceof TemporalAccessor) {
            return quote(RFC3339.format((TemporalAccessor) v));
        }
        if (v instanceof Enum) {
            return quote(((Enum<?>) v).name());
        }
        if (v instanceof List) {
            return quote(Arrays.deepToString(((List<?>) v).toArray()));
        }
        if (v.getClass().isArray()) {
            int n = Array.getLength(v);
            Object[] boxed = new Object[n];
            for (int i = 0; i < n; i++) {
                boxed[i] = Array.get(v, i);
            }
            return quote(Arrays.deepToString(boxed));
        }
        return quote(String.valueOf(v));
    }

    /**
     * 需要时加引号：空串、带空白、带等号、带引号、带控制字符的加双引号并转义；别的原样。
     * 和 Go SDK 的 quote 一个规则，日志里看起来才一致。
     */
    static String quote(String s) {
        if (s.isEmpty()) {
            return "\"\"";
        }
        boolean need = false;
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (Character.isWhitespace(c) || c == '"' || c == '=' || c == '\\' || Character.isISOControl(c)) {
                need = true;
                break;
            }
        }
        if (!need) {
            return s;
        }
        StringBuilder b = new StringBuilder(s.length() + 2).append('"');
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '"':
                    b.append("\\\"");
                    break;
                case '\\':
                    b.append("\\\\");
                    break;
                case '\n':
                    b.append("\\n");
                    break;
                case '\r':
                    b.append("\\r");
                    break;
                case '\t':
                    b.append("\\t");
                    break;
                default:
                    if (c < 0x20 || c == 0x7F) {
                        b.append(String.format("\\u%04x", (int) c));
                    } else {
                        b.append(c);
                    }
            }
        }
        return b.append('"').toString();
    }

    /** 按字节截断（上限 maxBytes），不会把一个中文字切成半个：切在 UTF-8 的边界上。 */
    static String truncateBytes(String s, int maxBytes) {
        if (s == null || s.isEmpty()) {
            return "";
        }
        long bytes = 0;
        int i = 0;
        while (i < s.length()) {
            int cp = s.codePointAt(i);
            int n = utf8Length(cp);
            if (bytes + n > maxBytes) {
                break;
            }
            bytes += n;
            i += Character.charCount(cp);
        }
        return s.substring(0, i);
    }

    private static int utf8Length(int cp) {
        if (cp < 0x80) {
            return 1;
        }
        if (cp < 0x800) {
            return 2;
        }
        if (cp < 0x10000) {
            return 3;
        }
        return 4;
    }

    /** 去掉首尾空白再按字节截断。结果和错误信息都这么处理，中心那边好显示。 */
    static String clip(String s, int maxBytes) {
        return truncateBytes(s == null ? "" : s.trim(), maxBytes);
    }

    /** 异常的文字描述，写进结果的 error 字段。 */
    static String describeError(Throwable t) {
        if (t instanceof JobCancelledException) {
            return "任务被取消";
        }
        if (t instanceof InterruptedException) {
            return "任务被中断";
        }
        // 「IllegalStateException: boom」：只写消息的话，NullPointerException 和自己抛的异常分不出来。
        // 多行的消息压成一行，完整堆栈另有日志行。
        String msg = firstLine(t.getMessage());
        return msg.isEmpty() ? t.getClass().getSimpleName() : t.getClass().getSimpleName() + ": " + msg;
    }

    private static String firstLine(String s) {
        if (s == null) {
            return "";
        }
        String line = s;
        int nl = indexOfLineBreak(s, 0);
        if (nl >= 0) {
            line = s.substring(0, nl);
        }
        return line.trim();
    }

    /** 第一处换行的位置（\n、\r、\r\n 都算）；没有就返回 -1。 */
    static int indexOfLineBreak(String s, int from) {
        for (int i = from; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c == '\n' || c == '\r') {
                return i;
            }
        }
        return -1;
    }

    /** 堆栈，一行一行写成文字。 */
    static String stackTrace(Throwable t) {
        StringWriter sw = new StringWriter();
        t.printStackTrace(new PrintWriter(sw));
        return sw.toString();
    }
}
