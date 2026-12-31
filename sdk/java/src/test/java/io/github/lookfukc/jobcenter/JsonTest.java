package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** 内置 JSON 读写：类型、严格程度、转义、嵌套上限。 */
class JsonTest {

    @Test
    void scalarsComeBackAsThePlainJavaTypes() {
        assertEquals(42L, Json.parse("42"));
        assertEquals(-7L, Json.parse("-7"));
        assertEquals(0L, Json.parse("-0"));
        assertEquals(1.5, Json.parse("1.5"));
        assertEquals(1000.0, Json.parse("1e3"));
        assertEquals(9.223372036854776E18, Json.parse("9223372036854775808"));
        assertEquals("text", Json.parse("\"text\""));
        assertEquals(Boolean.TRUE, Json.parse("true"));
        assertEquals(Boolean.FALSE, Json.parse("false"));
        assertNull(Json.parse("null"));
        assertEquals(5L, Json.parse(" 5\t\r\n"));
    }

    @Test
    void objectsKeepTheirOrderAndArraysAreLists() {
        Map<String, Object> m = Json.parseObject("{\"b\":[1,\"x\",true,null],\"a\":{\"c\":false}}");
        assertEquals(Arrays.asList("b", "a"), new ArrayList<>(m.keySet()));
        List<Object> b = Json.asArray(m.get("b"));
        assertEquals(Arrays.asList(1L, "x", Boolean.TRUE, null), b);
        assertEquals(Boolean.FALSE, Json.asObject(m.get("a")).get("c"));
        // string / integral：字段不存在时返回默认值，类型不符时抛出异常
        assertNull(Json.string(m, "nope"));
        assertEquals(5L, Json.integral(m, "nope", 5L));
        assertEquals(5L, Json.integral(Collections.singletonMap("n", 5.0), "n", 0L));
        assertThrows(Json.ParseException.class, () -> Json.string(m, "a"));
        assertThrows(Json.ParseException.class, () -> Json.integral(Collections.singletonMap("n", "5"), "n", 0L));
        assertThrows(Json.ParseException.class, () -> Json.integral(Collections.singletonMap("n", 5.5), "n", 0L));
        assertThrows(Json.ParseException.class, () -> Json.asArray(m));
        assertThrows(Json.ParseException.class, () -> Json.asObject(b));
    }

    @Test
    void escapesAreDecodedIncludingSurrogatePairs() {
        String s = (String) Json.parse("\"a\\\"b\\\\c\\n\\r\\t\\b\\f\\/\\u4f60\\u597d\\ud83d\\ude00\"");
        assertEquals("a\"b\\c\n\r\t\b\f/你好😀", s);
        // 深层嵌套到上限
        StringBuilder deep = new StringBuilder();
        for (int i = 0; i < Json.MAX_DEPTH; i++) {
            deep.append('[');
        }
        deep.append('1');
        for (int i = 0; i < Json.MAX_DEPTH; i++) {
            deep.append(']');
        }
        assertEquals(1L, unwrap(Json.parse(deep.toString()), Json.MAX_DEPTH), "嵌套 MAX_DEPTH 层，解包 MAX_DEPTH 次后才是 1");
        assertThrows(Json.ParseException.class, () -> Json.parse("[" + deep + "]"));
    }

    private static Object unwrap(Object v, int levels) {
        for (int i = 0; i < levels; i++) {
            v = Json.asArray(v).get(0);
        }
        return v;
    }

    @Test
    void anythingThatIsNotStrictJsonIsRejectedWithAPosition() {
        String[] bad = { "", "{", "[1,]", "{\"a\":1,}", "{'a':1}", "{a:1}", "01", "1.", ".5", "-", "+1", "1e", "1e400",
                "tru", "\"abc", "\"a\nb\"", "\"\\q\"", "\"\\x41\"", "\"\\ud800\"", "\"\\udc00\"", "\"\\ud800x\"",
                "\"\ud800\"", "{\"a\":1} extra", "1 2", "// 注释\n1", "<html>", "[1 2]" };
        for (String text : bad) {
            Json.ParseException e = assertThrows(Json.ParseException.class, () -> Json.parse(text), "应拒绝: " + text);
            assertTrue(e.getMessage() != null && !e.getMessage().isEmpty(), "错误信息应说明错误位置: " + text);
        }
        assertThrows(Json.ParseException.class, () -> Json.parse(null));
    }

    @Test
    void errorMessagesSayWhatIsWrong() {
        assertTrue(message(() -> Json.parse("{a:1}")).contains("对象的键必须加双引号"));
        assertTrue(message(() -> Json.parse("01")).contains("前导 0"));
        assertTrue(message(() -> Json.parse("{\"a\":1,\"b\":2 \"c\":3}")).contains("应为 ',' 或 '}'"));
        assertTrue(message(() -> Json.parse("{\"a\":1,}")).contains("不允许有逗号"), "末尾多余逗号应明确指出");
        assertTrue(message(() -> Json.parse("[1,]")).contains("不允许有逗号"));
        assertTrue(message(() -> Json.parse("[1 2]")).contains("应为 ',' 或 ']'"));
        assertTrue(message(() -> Json.parse("\"a\nb\"")).contains("控制字符必须转义"));
        assertTrue(message(() -> Json.parse("\"\\ud800\"")).contains("低位代理项"));
        assertTrue(message(() -> Json.parse("1 2")).contains("多余的内容"));
        assertTrue(message(() -> Json.parse("{\"a\":\n01}")).contains("第 2 行"));
    }

    private static String message(Runnable action) {
        return assertThrows(Json.ParseException.class, action::run).getMessage();
    }

    @Test
    void writingEscapesOnlyWhatHasToBeEscaped() {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("s", "a\"b\\c\n\r\t\b\f\u0001\u001f");
        m.put("han", "你好😀");
        m.put("lone", "\ud83d");
        m.put("list", Arrays.asList(1L, "x", Boolean.TRUE, null));
        m.put("empty", Collections.emptyMap());
        assertEquals("{\"s\":\"a\\\"b\\\\c\\n\\r\\t\\b\\f\\u0001\\u001f\",\"han\":\"你好😀\","
                + "\"lone\":\"\ufffd\",\"list\":[1,\"x\",true,null],\"empty\":{}}", Json.write(m));
        assertEquals("[]", Json.write(Collections.emptyList()));
        assertEquals("{}", Json.write(new LinkedHashMap<String, Object>()));
        assertEquals("\"\"", Json.write(""));
        assertEquals("\"ROUND\"", Json.write(RouteStrategy.ROUND));
    }

    @Test
    void writingRefusesWhatJsonHasNoWayToSay() {
        assertThrows(IllegalArgumentException.class, () -> Json.write(Double.NaN));
        assertThrows(IllegalArgumentException.class, () -> Json.write(Float.NEGATIVE_INFINITY));
        assertThrows(IllegalArgumentException.class, () -> Json.write(new Object()));
        Map<String, Object> loop = new LinkedHashMap<>();
        loop.put("self", loop);
        assertThrows(IllegalArgumentException.class, () -> Json.write(loop));
        // 嵌套上限：只有对象和数组算一层，最外层为第 0 层
        List<Object> ok = new ArrayList<>();
        List<Object> cur = ok;
        for (int i = 1; i < Json.MAX_DEPTH; i++) {
            List<Object> next = new ArrayList<>();
            cur.add(next);
            cur = next;
        }
        Json.write(ok);
        List<Object> tooDeep = new ArrayList<>();
        cur = tooDeep;
        for (int i = 1; i <= Json.MAX_DEPTH; i++) {
            List<Object> next = new ArrayList<>();
            cur.add(next);
            cur = next;
        }
        assertThrows(IllegalArgumentException.class, () -> Json.write(tooDeep));
    }

    @Test
    void whatIsWrittenParsesBackToTheSameThing() {
        Map<String, Object> original = new LinkedHashMap<>();
        original.put("name", "报表\n\"日\"结");
        original.put("count", 12L);
        original.put("ratio", 0.5);
        original.put("flags", Arrays.asList(Boolean.TRUE, null, "中"));
        Map<String, Object> nested = new LinkedHashMap<>();
        nested.put("deep", Collections.singletonList(Collections.singletonMap("k", "v")));
        original.put("nested", nested);
        Object parsed = Json.parse(Json.write(original));
        assertEquals(original, parsed);
        assertSame(String.class, Json.string(Json.asObject(parsed), "name").getClass());
    }
}
