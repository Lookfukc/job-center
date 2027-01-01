package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.Test;

import java.nio.charset.StandardCharsets;
import java.time.OffsetDateTime;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** 单次执行的状态记录：上下文、日志的记录与截断、推送时机、结果判定。 */
class RunTest {
    private static final long SEC = TimeUnit.SECONDS.toNanos(1);
    /** 30000 个汉字，90 KB：足以超过日志行、结果、错误信息三者的长度上限。 */
    private static final String BIG = repeat('字', 30000);

    private static RegisteredJob job(String name) {
        return RegisteredJob.fromDefinition(JobDefinition.builder().name(name).handler(ctx -> "ok").build(), "测试");
    }

    private static Run run() {
        Run r = new Run("r-1", "demo", job("j"), "j", "", 0, 0);
        r.started();
        return r;
    }

    private static String repeat(char c, int n) {
        char[] chars = new char[n];
        Arrays.fill(chars, c);
        return new String(chars);
    }

    private static List<String> messages(List<Run.LogLine> lines) {
        List<String> out = new ArrayList<>();
        for (Run.LogLine l : lines) {
            out.add(l.message);
        }
        return out;
    }

    private static int utf8(String s) {
        return s.getBytes(StandardCharsets.UTF_8).length;
    }

    @Test
    void theContextCarriesTheShardNumbers() {
        JobContext plain = new Run("r-45", "demo", job("sync.orders"), "sync.orders", "", 0, 0).ctx;
        assertEquals(0, plain.shardIndex());
        assertEquals(0, plain.shardTotal());

        JobContext piece = new Run("r-46", "demo", job("sync.orders"), "sync.orders", "", 0, 1,
                JobCenterSettings.levelRank("info"), 1, 3).ctx;
        assertEquals(1, piece.shardIndex());
        assertEquals(3, piece.shardTotal());
    }

    @Test
    void theContextCarriesWhatTheCenterSent() {
        Run r = new Run("r-42", "demo", job("sync.orders"), "sync.orders", "2026-12-24", 600, 3);
        r.started();
        JobContext ctx = r.ctx;
        assertEquals("sync.orders", ctx.jobName());
        assertEquals("2026-12-24", ctx.param());
        assertEquals(3, ctx.attempt());
        assertEquals("r-42", ctx.runId());
        assertFalse(ctx.isCancelled());
        long left = ctx.deadlineMillis() - System.currentTimeMillis();
        assertTrue(left > 590_000 && left <= 600_000, "截止时间距当前约 600 秒，当前为 " + left + "ms");
        assertThrows(JobCancelledException.class, () -> {
            r.cancel();
            assertTrue(ctx.isCancelled());
            ctx.throwIfCancelled();
        });
        // 通过上下文记录的日志写入同一次执行；该次执行的最低级别设为 debug，debug 级日志也记录
        Run free = new Run("r-43", "demo", job("sync.orders"), "sync.orders", "", 0, 0, JobCenterSettings.levelRank("debug"), 0, 0);
        assertEquals(0L, free.ctx.deadlineMillis());
        free.started();
        assertEquals(0L, free.ctx.deadlineMillis());
        assertArrayEquals(new String[] { "status", "result", "error", "startedAt", "finishedAt" },
                free.statusView().keySet().toArray(new String[0]));
        assertEquals("running", free.statusView().get("status"));
        free.ctx.logger().info("开始", "订单", 3, "标记", true);
        free.ctx.logger().warn("警告");
        free.ctx.logger().error("错误");
        free.ctx.logger().debug("调试");
        List<Run.LogLine> lines = free.takeLogs(0);
        assertEquals(Arrays.asList("info", "warn", "error", "debug"), levels(lines));
        assertEquals("开始 订单=3 标记=true", lines.get(0).message);
        // 默认最低级别为 info：低于该级别的不记录
        Run usual = new Run("r-44", "demo", job("sync.orders"), "sync.orders", "", 0, 0);
        usual.ctx.logger().debug("调试");
        usual.ctx.logger().info("信息");
        assertEquals(Arrays.asList("info"), levels(usual.takeLogs(0)));
    }

    private static List<String> levels(List<Run.LogLine> lines) {
        List<String> out = new ArrayList<>();
        for (Run.LogLine l : lines) {
            out.add(l.level);
        }
        return out;
    }

    @Test
    void multiLineMessagesAreSplitAndLongLinesAreCutOnACharacterBoundary() {
        Run r = run();
        assertEquals(3, r.log("info", "第一行\r\n第二行\n第三行"));
        r.log("warn", "a\r\nb\nc\n\nd");
        assertEquals(9, r.log("error", BIG), "前两条拆为 3 + 5 行（中间一个空行），BIG 为一行：缓冲中共 9 行");
        List<Run.LogLine> lines = r.takeLogs(0);
        assertEquals(9, lines.size());
        assertEquals(Arrays.asList("第一行", "第二行", "第三行", "a", "b", "c", "", "d"), messages(lines.subList(0, 8)));
        Run.LogLine cut = lines.get(8);
        assertTrue(utf8(cut.message) <= Run.MAX_LINE_BYTES && utf8(cut.message) >= Run.MAX_LINE_BYTES - 2,
                "截断至约 8 KB：" + utf8(cut.message));
        assertEquals("error", cut.level);
        OffsetDateTime.parse(cut.at);
        OffsetDateTime.parse((String) cut.toMap().get("at"));
        assertArrayEquals(new String[] { "at", "level", "message" }, cut.toMap().keySet().toArray(new String[0]));
        // 空消息、null 也计为一行（内容为空）
        assertEquals(1, run().log("info", ""));
        assertEquals(3, run().log("info", "\n\n"));
        assertEquals(1, run().log("info", null));
        // ASCII 恰好 8192 个不截断，8193 个截断为 8192
        Run a = run();
        a.log("info", repeat('x', Run.MAX_LINE_BYTES));
        a.log("info", repeat('y', Run.MAX_LINE_BYTES + 1));
        List<Run.LogLine> two = a.takeLogs(0);
        assertEquals(Run.MAX_LINE_BYTES, two.get(0).message.length());
        assertEquals(Run.MAX_LINE_BYTES, two.get(1).message.length());
        assertTrue(a.log("info", "tail") >= 1, "记录后返回缓冲中尚未推送的行数");
    }

    @Test
    void takingPuttingBackAndDroppingKeepTheOrder() {
        Run r = run();
        for (int i = 0; i < 5; i++) {
            r.log("info", "l" + i);
        }
        assertEquals(5, r.pendingLines());
        List<Run.LogLine> first = r.takeLogs(2);
        assertEquals(Arrays.asList("l0", "l1"), messages(first));
        assertEquals(3, r.pendingLines());
        r.putBack(first);
        assertEquals(5, r.pendingLines());
        r.putBack(null);
        r.putBack(Collections.<Run.LogLine>emptyList());
        assertEquals(5, r.pendingLines());
        assertEquals(Arrays.asList("l0", "l1", "l2", "l3", "l4"), messages(r.takeLogs(0)));
        assertEquals(0, r.pendingLines());
        assertTrue(r.takeLogs(0).isEmpty());
        // 丢弃之后：缓冲清空、不再记录、放回的日志也丢弃
        r.log("info", "after");
        r.dropLogs();
        assertEquals(0, r.pendingLines());
        assertEquals(0, r.log("info", "more"));
        r.putBack(first);
        assertTrue(r.takeLogs(0).isEmpty());
        assertFalse(r.isDropped(), "丢弃缓冲不等于日志超过上限");
    }

    @Test
    void aRunRecordsAtMostTwentyThousandLinesInTotalPushedOnesIncluded() {
        Run r = run();
        int recorded = 0;
        for (int i = 0; i < 200; i++) {
            r.log("info", "l" + i);
            recorded++;
        }
        assertEquals(64, r.takeLogs(64).size());
        assertEquals(136, r.pendingLines());
        StringBuilder chunk = new StringBuilder();
        while (recorded < Run.MAX_LINES - 1) {
            chunk.setLength(0);
            for (int k = 0; k < 100 && recorded < Run.MAX_LINES - 1; k++) {
                if (k > 0) {
                    chunk.append('\n');
                }
                chunk.append('x');
                recorded++;
            }
            r.log("info", chunk.toString());
        }
        assertFalse(r.isDropped(), "尚未达到上限");
        assertEquals(Run.MAX_LINES - 64, r.log("info", "last one"),
                "恰好记满 20000 行，之后不再记录；返回值为缓冲中尚未推送的行数（此前已取走 64）");
        assertFalse(r.isDropped(), "恰好达到上限不算丢弃");
        r.log("info", "over");
        assertTrue(r.isDropped());
        List<Run.LogLine> rest = r.takeLogs(0);
        assertEquals(Run.MAX_LINES - 64, rest.size());
        assertEquals("last one", rest.get(rest.size() - 1).message);
    }

    @Test
    void flushesAreDueByLineCountOrByTimeAndBackOffAfterAFailure() {
        Run r = run();
        long t0 = System.nanoTime();
        assertFalse(r.flushDue(t0 + SEC, SEC, 64), "无日志时无需推送");
        r.log("info", "one");
        assertFalse(r.flushDue(t0, SEC, 64), "刚推送过（或刚开始），间隔未到");
        assertTrue(r.flushDue(t0 + 2 * SEC, SEC, 64), "满一个间隔即推送");
        r.flushSucceeded();
        long t1 = System.nanoTime();
        assertFalse(r.flushDue(t1 + SEC / 2, SEC, 2));
        r.log("info", "two");
        assertTrue(r.flushDue(t1, SEC, 2), "凑够行数即推送，无需等待");
        // 失败一次：间隔加倍
        r.flushFailed(SEC / 2);
        assertFalse(r.flushDue(t1 + SEC / 2 + 1, SEC, 64));
        assertFalse(r.flushDue(t1 + SEC, SEC, 64));
        assertTrue(r.flushDue(t1 + 3 * SEC, SEC, 64));
        // 再次失败：加至 4 倍
        r.flushFailed(SEC / 2);
        assertFalse(r.flushDue(t1 + SEC + 20, SEC, 64));
        assertTrue(r.flushDue(t1 + 3 * SEC, SEC, 64), "退避 2 秒：3 秒时应推送");
        // 后续退避时间递增，上限 30 秒
        for (int i = 0; i < 10; i++) {
            r.flushFailed(4 * SEC);
        }
        assertFalse(r.flushDue(t1 + 29 * SEC, SEC, 64));
        assertTrue(r.flushDue(t1 + 31 * SEC, SEC, 64));
        r.flushSucceeded();
        assertTrue(r.flushDue(t1 + 31 * SEC, SEC, 64), "推送成功后恢复正常间隔");
        r.dropLogs();
        r.putBack(Collections.singletonList(new Run.LogLine(LogFormat.now(), "info", "x")));
        assertFalse(r.flushDue(t1 + 86_400 * SEC, SEC, 1), "丢弃后不再推送");
    }

    @Test
    void theFirstResultWinsAndLongTextIsCut() {
        Run r = run();
        assertTrue(r.markFinished("success", "  " + BIG + "  ", null));
        assertFalse(r.markFinished("failed", "late", "late error"));
        assertTrue(r.isFinished());
        Map<String, Object> body = r.reportBody(null);
        assertArrayEquals(new String[] { "status", "result", "startedAt", "finishedAt" }, body.keySet().toArray(new String[0]));
        assertEquals("success", body.get("status"));
        String result = (String) body.get("result");
        assertTrue(utf8(result) <= Run.MAX_RESULT_BYTES && utf8(result) >= Run.MAX_RESULT_BYTES - 2,
                "结果截断至约 64 KB：" + utf8(result));
        assertTrue(((String) body.get("startedAt")).compareTo((String) body.get("finishedAt")) <= 0);
        assertEquals("success", r.statusView().get("status"));
        assertEquals(result, r.statusView().get("result"));
        // 失败：错误信息截断至 4 KB，无结果时不携带 result
        Run f = run();
        assertTrue(f.markFinished("failed", "  ", BIG));
        assertFalse(f.markFinished("success", "too late", ""));
        Map<String, Object> fb = f.reportBody(null);
        assertArrayEquals(new String[] { "status", "error", "startedAt", "finishedAt" }, fb.keySet().toArray(new String[0]));
        assertEquals("failed", fb.get("status"));
        String error = (String) fb.get("error");
        assertTrue(utf8(error) <= Run.MAX_ERROR_BYTES && utf8(error) >= Run.MAX_ERROR_BYTES - 2,
                "错误信息截断至约 4 KB：" + utf8(error));
        // 上报结果时携带尚未推送的日志
        f.log("info", "late line");
        Map<String, Object> withLogs = f.reportBody(f.takeLogs(0));
        assertEquals(Collections.singletonList("late line"), FakeCenter.messages(FakeCenter.linesOf(withLogs)));
        assertArrayEquals(new String[] { "status", "error", "startedAt", "finishedAt", "logs" },
                withLogs.keySet().toArray(new String[0]));
        assertTrue(f.reportBody(Collections.<Run.LogLine>emptyList()).containsKey("logs") == false);
    }

    @Test
    void logsTooBigForOneRequestAreChunkedFromTheStartAndTheReportKeepsHeadAndTail() {
        List<Run.LogLine> lines = new ArrayList<>();
        for (int i = 0; i < 100; i++) {
            lines.add(new Run.LogLine(LogFormat.now(), "info", "line-" + i));
        }
        int base = 300;
        int total = base + Run.logSize(lines);
        assertTrue(Run.fitForReport(lines, base, total) == lines, "放得下时原样返回");
        assertTrue(Run.fitForReport(Collections.<Run.LogLine>emptyList(), base, 1).isEmpty());
        // 分批：取出的行加上 base 不超过上限，再多一行就超过
        int budget = 600;
        int n = Run.chunkSize(lines, base, budget);
        assertTrue(n > 1, "600 字节至少放下几行，实际 " + n);
        assertTrue(base + Run.logSize(lines.subList(0, n)) <= budget);
        assertTrue(base + Run.logSize(lines.subList(0, n + 1)) > budget);
        assertEquals(100, Run.chunkSize(lines, base, total), "上限恰好容纳全部时全部取出");
        assertEquals(1, Run.chunkSize(lines, base, base + 1), "第一行就放不下时也取出一行，避免原地打转");
        // 放不下：保留开头和结尾各一部分，中间用一行说明代替，体积不超过上限
        List<Run.LogLine> kept = Run.fitForReport(lines, base, budget);
        assertTrue(base + Run.logSize(kept) <= budget,
                "终报体积 " + (base + Run.logSize(kept)) + " 应不超过 " + budget);
        int marker = -1;
        for (int i = 0; i < kept.size(); i++) {
            if ("warn".equals(kept.get(i).level)) {
                marker = i;
            }
        }
        assertTrue(marker > 0 && marker < kept.size() - 1, "说明行应在开头和结尾之间: " + messages(kept));
        List<String> texts = messages(kept);
        int head = marker;
        int tail = kept.size() - marker - 1;
        assertEquals("中间省略 " + (100 - head - tail) + " 行日志（保留开头 " + head + " 行、结尾 " + tail + " 行）",
                texts.get(marker));
        List<String> expect = new ArrayList<>(messages(lines.subList(0, head)));
        expect.add(texts.get(marker));
        expect.addAll(messages(lines.subList(100 - tail, 100)));
        assertEquals(expect, texts, "保留的是开头和结尾的原始行，顺序不变");
        // 请求体中每行按带逗号估算，与实际写出的 JSON 相差不过方括号和一个逗号
        int written = utf8(Json.write(Run.toMaps(lines)));
        assertEquals(Run.logSize(lines) + 1, written, "估算 " + Run.logSize(lines) + "，实际 " + written);
    }

    @Test
    void cancellingSetsTheFlagAndInterruptsTheJobsThread() throws Exception {
        final Run r = new Run("r-c", "demo", job("j"), "j", "", 0, 0);
        final CountDownLatch interrupted = new CountDownLatch(1);
        final AtomicBoolean sawIt = new AtomicBoolean();
        Thread t = new Thread(() -> {
            r.thread = Thread.currentThread();
            try {
                Thread.sleep(30_000);
            } catch (InterruptedException e) {
                sawIt.set(true);
                interrupted.countDown();
            }
        }, "run-thread");
        t.setDaemon(true);
        t.start();
        while (r.thread == null) {
            Thread.sleep(5);
        }
        r.cancel();
        assertTrue(interrupted.await(5, TimeUnit.SECONDS), "取消时应中断任务线程");
        assertTrue(sawIt.get());
        assertTrue(r.ctx.isCancelled());
        assertThrows(JobCancelledException.class, r.ctx::throwIfCancelled);
        t.join(5000);
        assertFalse(t.isAlive());
        // 已结束的执行：取消只设置标记，不再中断
        Run done = run();
        done.thread = new Thread(() -> {
            throw new IllegalStateException("不应被启动");
        });
        done.markFinished("success", "x", "");
        done.cancel();
        assertTrue(done.ctx.isCancelled());
    }
}
