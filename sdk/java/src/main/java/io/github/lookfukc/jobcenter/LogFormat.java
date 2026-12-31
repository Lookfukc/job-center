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

/** 日志行的格式化：时间、键值对、截断、引号，以及将异常转换为单行文本。 */
final class LogFormat {
    private static final DateTimeFormatter RFC3339 = DateTimeFormatter.ISO_OFFSET_DATE_TIME;

    private LogFormat() {
    }

    /** 当前时间，RFC 3339 格式（毫秒精度，带时区），与中心格式一致。 */
    static String now() {
        return RFC3339.format(OffsetDateTime.now());
    }

    static String format(Instant t) {
        return DateTimeFormatter.ISO_OFFSET_DATE_TIME.format(t.atOffset(OffsetDateTime.now().getOffset()));
    }

    /**
     * 将「消息 + 键值对」拼接为一行：消息后跟一个空格，然后是 k=v，各键值对之间以空格分隔。
     * 值的写法见 {@link #quote}；键为空、键不是字符串、末尾多出的单个键，均不输出。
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

    /**
     * 值的写法：字符串必要时加引号，数字和布尔值按原值输出，时间按 RFC 3339 格式化并加引号，其余类型 toString 后加引号。
     */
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
     * 必要时加引号：空串、含空白、等号、引号或控制字符的字符串加双引号并转义；其余按原值返回。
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

    /** 按字节截断（上限 maxBytes），在 UTF-8 字符边界处截断，不会截断单个字符。 */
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

    /** 去掉首尾空白后按字节截断。执行结果和错误信息均按此处理，便于中心显示。 */
    static String clip(String s, int maxBytes) {
        return truncateBytes(s == null ? "" : s.trim(), maxBytes);
    }

    /** 异常的文本描述，写入结果的 error 字段。 */
    static String describeError(Throwable t) {
        if (t instanceof JobCancelledException) {
            return "任务被取消";
        }
        if (t instanceof InterruptedException) {
            return "任务被中断";
        }
        // 格式为「IllegalStateException: boom」：只写消息时，NullPointerException 与任务代码抛出的异常无法区分。
        // 多行消息压缩为一行，完整堆栈由单独的日志行记录。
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

    /** 第一处换行的位置（\n、\r、\r\n 均计）；不存在时返回 -1。 */
    static int indexOfLineBreak(String s, int from) {
        for (int i = from; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c == '\n' || c == '\r') {
                return i;
            }
        }
        return -1;
    }

    /** 堆栈，逐行写成文本。 */
    static String stackTrace(Throwable t) {
        StringWriter sw = new StringWriter();
        t.printStackTrace(new PrintWriter(sw));
        return sw.toString();
    }
}
