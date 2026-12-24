package io.github.lookfukc.jobcenter;

import java.lang.reflect.Array;
import java.math.BigDecimal;
import java.math.BigInteger;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 极简的 JSON 读写，只给这个 Starter 自己用：任务参数、日志、结果都要经它上线，所以不能靠第三方库
 * （这个 jar 要能在只有 JDK 和 Spring Framework 的程序里跑）。
 *
 * 读：只认 RFC 8259 的写法——不加引号的键、单引号、尾逗号、注释都不认；读完最后一个值后面还有字符就算错；
 * 嵌套最多 {@link #MAX_DEPTH} 层。解出来的是最普通的 Java 类型：{@link LinkedHashMap}（键按出现顺序）、
 * {@link ArrayList}、String、Long、Double、Boolean、null。数字没有小数和指数、又在 long 范围内就是 Long，否则是 Double。
 *
 * 写：Map 写成对象，Iterable 和数组写成数组，字符串按规则转义，非原样保留的只有引号、反斜杠和控制字符；
 * 非_ascii 字符原样写出，不转成 \\uXXXX。写不了的类型（对象、NaN、无穷大）直接报错，不猜。
 */
final class Json {
    /** 嵌套的层数上限：中心和执行器都不会发这么深的结构，太深的多半是坏数据。 */
    static final int MAX_DEPTH = 64;

    private static final char[] HEX = "0123456789abcdef".toCharArray();

    private Json() {
    }

    /** JSON 读不出来时抛的错。是 IllegalArgumentException，不用单独 catch。 */
    static final class ParseException extends IllegalArgumentException {
        ParseException(String message) {
            super(message);
        }
    }

    /** 解一段 JSON 文本，返回它表示的值（见类注释里的类型）。 */
    static Object parse(String text) {
        if (text == null) {
            throw new ParseException("JSON 文本是空的（null）");
        }
        Parser p = new Parser(text);
        p.skipWs();
        Object v = p.value(0);
        p.skipWs();
        if (p.pos != p.len) {
            throw p.error("后面还有多余的内容");
        }
        return v;
    }

    /** 解一段 JSON 文本，要求它是一个对象。 */
    static Map<String, Object> parseObject(String text) {
        return asObject(parse(text));
    }

    @SuppressWarnings("unchecked")
    static Map<String, Object> asObject(Object v) {
        if (!(v instanceof Map)) {
            throw new ParseException("这段 JSON 不是对象，而是 " + typeName(v));
        }
        return (Map<String, Object>) v;
    }

    @SuppressWarnings("unchecked")
    static List<Object> asArray(Object v) {
        if (!(v instanceof List)) {
            throw new ParseException("这段 JSON 不是数组，而是 " + typeName(v));
        }
        return (List<Object>) v;
    }

    private static String typeName(Object v) {
        if (v == null) {
            return "null";
        }
        if (v instanceof Map) {
            return "对象";
        }
        if (v instanceof List) {
            return "数组";
        }
        if (v instanceof String) {
            return "字符串";
        }
        if (v instanceof Long || v instanceof Double) {
            return "数字";
        }
        return "布尔值";
    }

    /** 取一个字符串字段。没有就是 null；有但不是字符串就报错（线上的字段类型是固定的，错了就是发错了）。 */
    static String string(Map<String, Object> m, String key) {
        Object v = m.get(key);
        if (v == null) {
            return null;
        }
        if (!(v instanceof String)) {
            throw new ParseException("字段 " + key + " 应该是字符串");
        }
        return (String) v;
    }

    /** 取一个整数字段。没有就是 def；有但不是整数（带小数、不是数字）就报错。 */
    static long integral(Map<String, Object> m, String key, long def) {
        Object v = m.get(key);
        if (v == null) {
            return def;
        }
        if (v instanceof Long) {
            return (Long) v;
        }
        if (v instanceof Double) {
            double d = (Double) v;
            if (d == Math.rint(d) && !Double.isInfinite(d) && Math.abs(d) < 9.0e18) {
                return (long) d;
            }
        }
        throw new ParseException("字段 " + key + " 应该是整数");
    }

    /** 把一个值写成 JSON 文本。 */
    static String write(Object v) {
        StringBuilder b = new StringBuilder();
        writeValue(b, v, 0);
        return b.toString();
    }

    private static void writeValue(StringBuilder b, Object v, int depth) {
        // 只有对象和数组算一层：最外面是第 0 层，第 MAX_DEPTH 层就不让写了
        if (depth >= MAX_DEPTH
                && (v instanceof Map || v instanceof Iterable || (v != null && v.getClass().isArray()))) {
            throw new IllegalArgumentException("JSON 嵌套太深（最多 " + MAX_DEPTH + " 层）");
        }
        if (v == null) {
            b.append("null");
        } else if (v instanceof String) {
            writeString(b, (String) v);
        } else if (v instanceof Boolean || v instanceof Integer || v instanceof Long || v instanceof Short
                || v instanceof Byte || v instanceof BigInteger || v instanceof BigDecimal) {
            b.append(v.toString());
        } else if (v instanceof CharSequence) {
            writeString(b, v.toString());
        } else if (v instanceof Character) {
            writeString(b, v.toString());
        } else if (v instanceof Double) {
            writeFloating(b, (Double) v);
        } else if (v instanceof Float) {
            writeFloating(b, (Float) v);
        } else if (v instanceof Enum) {
            writeString(b, ((Enum<?>) v).name());
        } else if (v instanceof Map) {
            b.append('{');
            boolean first = true;
            for (Map.Entry<?, ?> e : ((Map<?, ?>) v).entrySet()) {
                if (!first) {
                    b.append(',');
                }
                first = false;
                writeString(b, String.valueOf(e.getKey()));
                b.append(':');
                writeValue(b, e.getValue(), depth + 1);
            }
            b.append('}');
        } else if (v instanceof Iterable) {
            b.append('[');
            boolean first = true;
            for (Object item : (Iterable<?>) v) {
                if (!first) {
                    b.append(',');
                }
                first = false;
                writeValue(b, item, depth + 1);
            }
            b.append(']');
        } else if (v.getClass().isArray()) {
            b.append('[');
            int n = Array.getLength(v);
            for (int i = 0; i < n; i++) {
                if (i > 0) {
                    b.append(',');
                }
                writeValue(b, Array.get(v, i), depth + 1);
            }
            b.append(']');
        } else {
            throw new IllegalArgumentException("JSON 写不了 " + v.getClass().getName() + " 类型的值");
        }
    }

    private static void writeFloating(StringBuilder b, double d) {
        if (Double.isNaN(d) || Double.isInfinite(d)) {
            throw new IllegalArgumentException("JSON 里没有 NaN 和无穷大，写不了 " + d);
        }
        b.append(Double.toString(d));
    }

    static void writeString(StringBuilder b, String s) {
        b.append('"');
        int n = s.length();
        for (int i = 0; i < n; i++) {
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
                case '\b':
                    b.append("\\b");
                    break;
                case '\f':
                    b.append("\\f");
                    break;
                default:
                    if (c < 0x20) {
                        unicodeEscape(b, c);
                    } else if (c >= 0xD800 && c <= 0xDBFF) {
                        // 代理对是合法的字符（emoji 等），原样写出；落单的代理项编码不成 UTF-8，换成 U+FFFD
                        if (i + 1 < n && s.charAt(i + 1) >= 0xDC00 && s.charAt(i + 1) <= 0xDFFF) {
                            b.append(c).append(s.charAt(++i));
                        } else {
                            b.append('\uFFFD');
                        }
                    } else if (c >= 0xDC00 && c <= 0xDFFF) {
                        b.append('\uFFFD');
                    } else {
                        b.append(c);
                    }
            }
        }
        b.append('"');
    }

    private static void unicodeEscape(StringBuilder b, char c) {
        b.append("\\u00").append(HEX[c >>> 4]).append(HEX[c & 15]);
    }

    /** 递归下降的读法器。 */
    private static final class Parser {
        private final String s;
        private final int len;
        private int pos;

        Parser(String s) {
            this.s = s;
            this.len = s.length();
        }

        ParseException error(String what) {
            int line = 1;
            int col = 1;
            for (int i = 0; i < pos && i < len; i++) {
                char c = s.charAt(i);
                if (c == '\n') {
                    line++;
                    col = 1;
                } else {
                    col++;
                }
            }
            String at = pos < len ? "（这里是 '" + printable(s.charAt(pos)) + "'）" : "（文本到这里就完了）";
            return new ParseException("JSON 第 " + line + " 行第 " + col + " 个字符" + at + what);
        }

        private static String printable(char c) {
            return c < 0x20 || c == 0x7F ? String.format("\\u%04x", (int) c) : String.valueOf(c);
        }

        void skipWs() {
            while (pos < len) {
                char c = s.charAt(pos);
                if (c == ' ' || c == '\t' || c == '\n' || c == '\r') {
                    pos++;
                } else {
                    break;
                }
            }
        }

        private char peek() {
            if (pos >= len) {
                throw error("没了，JSON 没写完");
            }
            return s.charAt(pos);
        }

        private void expect(char c) {
            if (pos >= len || s.charAt(pos) != c) {
                throw error("应该是 '" + c + "'");
            }
            pos++;
        }

        private boolean eat(char c) {
            if (pos < len && s.charAt(pos) == c) {
                pos++;
                return true;
            }
            return false;
        }

        Object value(int depth) {
            char c = peek();
            // 只有对象和数组算一层：最外面是第 0 层，第 MAX_DEPTH 层就不让读了
            if (depth >= MAX_DEPTH && (c == '{' || c == '[')) {
                throw error("嵌套太深（最多 " + MAX_DEPTH + " 层）");
            }
            switch (c) {
                case '{':
                    return object(depth);
                case '[':
                    return array(depth);
                case '"':
                    return string();
                case 't':
                    literal("true");
                    return Boolean.TRUE;
                case 'f':
                    literal("false");
                    return Boolean.FALSE;
                case 'n':
                    literal("null");
                    return null;
                default:
                    if (c == '-' || (c >= '0' && c <= '9')) {
                        return number();
                    }
                    throw error("不是 JSON 里能有的东西");
            }
        }

        private void literal(String word) {
            if (!s.startsWith(word, pos)) {
                throw error("应该是 " + word);
            }
            pos += word.length();
        }

        private Map<String, Object> object(int depth) {
            expect('{');
            Map<String, Object> m = new LinkedHashMap<>();
            skipWs();
            if (eat('}')) {
                return m;
            }
            while (true) {
                skipWs();
                if (peek() != '"') {
                    throw error("对象的键要加双引号");
                }
                String key = string();
                skipWs();
                expect(':');
                skipWs();
                m.put(key, value(depth + 1));
                skipWs();
                if (eat(',')) {
                    skipWs();
                    if (pos < len && s.charAt(pos) == '}') {
                        throw error("逗号后面少了一对键值（最后一个值后面不该有逗号）");
                    }
                    continue;
                }
                if (eat('}')) {
                    return m;
                }
                throw error("应该是 ',' 或 '}'");
            }
        }

        private List<Object> array(int depth) {
            expect('[');
            List<Object> l = new ArrayList<>();
            skipWs();
            if (eat(']')) {
                return l;
            }
            while (true) {
                skipWs();
                l.add(value(depth + 1));
                skipWs();
                if (eat(',')) {
                    skipWs();
                    if (pos < len && s.charAt(pos) == ']') {
                        throw error("逗号后面少了一个值（最后一个值后面不该有逗号）");
                    }
                    continue;
                }
                if (eat(']')) {
                    return l;
                }
                throw error("应该是 ',' 或 ']'");
            }
        }

        private String string() {
            expect('"');
            StringBuilder b = new StringBuilder();
            while (true) {
                if (pos >= len) {
                    throw error("字符串没有收尾的引号");
                }
                char c = s.charAt(pos++);
                if (c == '"') {
                    return b.toString();
                }
                if (c == '\\') {
                    escape(b);
                } else if (c < 0x20) {
                    throw error("控制字符要转义");
                } else if (c >= 0xD800 && c <= 0xDBFF) {
                    // 原样写的代理对：后面必须紧跟低位代理项
                    if (pos >= len || s.charAt(pos) < 0xDC00 || s.charAt(pos) > 0xDFFF) {
                        throw error("落单的高位代理项");
                    }
                    b.append(c).append(s.charAt(pos++));
                } else if (c >= 0xDC00 && c <= 0xDFFF) {
                    throw error("落单的低位代理项");
                } else {
                    b.append(c);
                }
            }
        }

        private void escape(StringBuilder b) {
            if (pos >= len) {
                throw error("转义没写完");
            }
            char e = s.charAt(pos++);
            switch (e) {
                case '"':
                    b.append('"');
                    break;
                case '\\':
                    b.append('\\');
                    break;
                case '/':
                    b.append('/');
                    break;
                case 'b':
                    b.append('\b');
                    break;
                case 'f':
                    b.append('\f');
                    break;
                case 'n':
                    b.append('\n');
                    break;
                case 'r':
                    b.append('\r');
                    break;
                case 't':
                    b.append('\t');
                    break;
                case 'u':
                    char hi = hex4();
                    if (hi >= 0xD800 && hi <= 0xDBFF) {
                        if (pos + 1 >= len || s.charAt(pos) != '\\' || s.charAt(pos + 1) != 'u') {
                            throw error("转义的高位代理项后面要跟着 \\uDC00–\\uDFFF 的低位代理项");
                        }
                        pos += 2;
                        char lo = hex4();
                        if (lo < 0xDC00 || lo > 0xDFFF) {
                            throw error("转义的高位代理项后面要跟着 \\uDC00–\\uDFFF 的低位代理项");
                        }
                        b.append(hi).append(lo);
                    } else if (hi >= 0xDC00 && hi <= 0xDFFF) {
                        throw error("落单的低位代理项");
                    } else {
                        b.append(hi);
                    }
                    break;
                default:
                    throw error("不认识的转义 \\" + printable(e));
            }
        }

        private char hex4() {
            if (pos + 4 > len) {
                throw error("\\u 后面要跟 4 位十六进制数字");
            }
            int v = 0;
            for (int i = 0; i < 4; i++) {
                char c = s.charAt(pos++);
                int d;
                if (c >= '0' && c <= '9') {
                    d = c - '0';
                } else if (c >= 'a' && c <= 'f') {
                    d = c - 'a' + 10;
                } else if (c >= 'A' && c <= 'F') {
                    d = c - 'A' + 10;
                } else {
                    throw error("\\u 后面要是十六进制数字");
                }
                v = (v << 4) | d;
            }
            return (char) v;
        }

        private Object number() {
            int start = pos;
            eat('-');
            if (eat('0')) {
                if (pos < len && digit(s.charAt(pos))) {
                    throw error("0 后面不能直接跟数字（前导 0 不合法）");
                }
            } else {
                if (pos >= len || !digit(s.charAt(pos))) {
                    throw error("数字写得不对");
                }
                while (pos < len && digit(s.charAt(pos))) {
                    pos++;
                }
            }
            boolean floating = false;
            if (eat('.')) {
                floating = true;
                if (pos >= len || !digit(s.charAt(pos))) {
                    throw error("小数点后面要有数字");
                }
                while (pos < len && digit(s.charAt(pos))) {
                    pos++;
                }
            }
            if (pos < len && (s.charAt(pos) == 'e' || s.charAt(pos) == 'E')) {
                floating = true;
                pos++;
                if (pos < len && (s.charAt(pos) == '+' || s.charAt(pos) == '-')) {
                    pos++;
                }
                if (pos >= len || !digit(s.charAt(pos))) {
                    throw error("指数后面要有数字");
                }
                while (pos < len && digit(s.charAt(pos))) {
                    pos++;
                }
            }
            String text = s.substring(start, pos);
            if (!floating) {
                try {
                    return Long.valueOf(text);
                } catch (NumberFormatException overflow) {
                    // 超出 long 的范围，按 double 算
                }
            }
            double d = Double.parseDouble(text);
            if (Double.isInfinite(d)) {
                throw error("数字太大");
            }
            return d;
        }

        private static boolean digit(char c) {
            return c >= '0' && c <= '9';
        }
    }
}
