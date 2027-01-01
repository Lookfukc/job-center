package io.github.lookfukc.jobcenter;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.locks.ReentrantLock;

/**
 * 一次执行的全部状态：日志缓冲、结果、错误、是否结束，以及传给任务代码的 {@link JobContext}。
 * 日志缓冲由互斥锁保护；结束标记以首个为准——超时、终止、正常返回、关闭四者中仅有一个能确定结果。
 */
final class Run {
    /** 一行日志最多 8 KB。 */
    static final int MAX_LINE_BYTES = 8 << 10;
    /** 一次执行最多记录 20000 行。 */
    static final int MAX_LINES = 20000;
    /** 结果最多 64 KB。 */
    static final int MAX_RESULT_BYTES = 64 << 10;
    /** 错误最多 4 KB。 */
    static final int MAX_ERROR_BYTES = 4 << 10;

    static final String RUNNING = "running";
    static final String SUCCESS = "success";
    static final String FAILED = "failed";

    final String runId;
    final String app;
    final String jobName;
    final String param;
    final long timeoutSec;
    final int attempt;
    /** 记录的最低日志级别 */
    private final int minLevel;
    /** 分片广播时为分片序号和总分片数；非分片广播的执行均为 0。 */
    private final int shardIndex;
    private final int shardTotal;
    final RegisteredJob job;
    final RunContext ctx = new RunContext();

    private final Object lock = new Object();
    /** 日志缓冲：推送给中心失败的行会放回，因此须保持顺序。 */
    private final List<LogLine> logs = new ArrayList<>();
    private boolean logsDead;
    /** 本次执行共记录的行数（已推送的也计入）：达到上限后不再记录。 */
    private int logsTotal;
    private boolean dropped;
    private boolean finished;
    private String status = RUNNING;
    private String result = "";
    private String error = "";
    private String startedAt = "";
    private String finishedAt = "";
    private long finishedNanos;
    private long lastFlushNanos;
    private long nextFlushNanos;
    private int flushFailures;

    /** 取消标记：超时、被终止、执行器关闭时置 true，同时中断任务线程。 */
    volatile boolean cancelled;
    /** 日志不再单独推送（随结果一起上报）。 */
    volatile boolean logsClosed;
    /** 任务所在的线程，取消时中断它。 */
    volatile Thread thread;
    /** 任务线程全部结束（包括上报结果）后才放行。 */
    final CountDownLatch done = new CountDownLatch(1);
    /**
     * 串行化本次执行发往中心的请求（推送日志、上报结果），保证同一次执行的日志按顺序到达。
     * 每次执行一把：等待它只会被同一次执行的发送挡住，执行器关闭时按剩余时间限时等待。
     */
    final ReentrantLock sendLock = new ReentrantLock();

    /** 最低日志级别为 info 的执行 */
    Run(String runId, String app, RegisteredJob job, String jobName, String param, long timeoutSec, int attempt) {
        this(runId, app, job, jobName, param, timeoutSec, attempt, JobCenterSettings.levelRank("info"), 0, 0);
    }

    /**
     * minLevel 为记录的最低日志级别，见 {@link JobCenterSettings#levelRank(String)}：低于该级别的日志不记录、不上报。
     * shardIndex、shardTotal 为分片广播的分片号，见 {@link JobContext#shardIndex()}。
     */
    Run(String runId, String app, RegisteredJob job, String jobName, String param, long timeoutSec, int attempt, int minLevel,
            int shardIndex, int shardTotal) {
        this.runId = runId;
        this.app = app;
        this.job = job;
        this.jobName = jobName;
        this.param = param;
        this.timeoutSec = timeoutSec;
        this.attempt = attempt;
        this.minLevel = minLevel;
        this.shardIndex = shardIndex;
        this.shardTotal = shardTotal;
    }

    /** 记录开始时间。 */
    void started() {
        long now = System.nanoTime();
        synchronized (lock) {
            startedAt = LogFormat.now();
            ctx.startedEpochMillis = System.currentTimeMillis();
            lastFlushNanos = now;
            nextFlushNanos = now;
        }
    }

    /**
     * 记录一行（或多行：含换行的消息拆开记录）。一次执行累计达到 20000 行后不再记录（已推送的也计入），
     * 单行超过 8 KB 时按字节截断。
     *
     * @return 记录后缓冲中尚未推送的行数
     */
    int log(String level, String message) {
        int pending;
        synchronized (lock) {
            if (JobCenterSettings.levelRank(level) < minLevel) {
                return logsDead ? 0 : logs.size();
            }
            for (String line : splitLines(message)) {
                if (logsTotal >= MAX_LINES) {
                    dropped = true;
                    break;
                }
                logsTotal++;
                logs.add(new LogLine(LogFormat.now(), level, LogFormat.truncateBytes(line, MAX_LINE_BYTES)));
            }
            pending = logsDead ? 0 : logs.size();
        }
        Runnable k = kick;
        if (k != null) {
            k.run();
        }
        return pending;
    }

    /** 记录日志后由执行器检查是否需要推送（执行器在运行任务前设置）。 */
    volatile Runnable kick;

    private static String[] splitLines(String message) {
        if (message == null) {
            return new String[] { "" };
        }
        String[] parts = message.split("\n", -1);
        for (int i = 0; i < parts.length; i++) {
            if (parts[i].endsWith("\r")) {
                parts[i] = parts[i].substring(0, parts[i].length() - 1);
            }
        }
        return parts;
    }

    /** 取出最多 max 行（max ≤ 0 表示全部）。没有时返回空列表。 */
    List<LogLine> takeLogs(int max) {
        synchronized (lock) {
            if (logsDead || logs.isEmpty()) {
                return new ArrayList<>();
            }
            int n = max <= 0 || max > logs.size() ? logs.size() : max;
            List<LogLine> out = new ArrayList<>(logs.subList(0, n));
            logs.subList(0, n).clear();
            return out;
        }
    }

    /** 推送失败的行放回最前面，下次优先推送。 */
    void putBack(List<LogLine> lines) {
        if (lines == null || lines.isEmpty()) {
            return;
        }
        synchronized (lock) {
            if (logsDead) {
                return;
            }
            logs.addAll(0, lines);
        }
    }

    /** 这些日志不再推送（中心已拒绝，或已随结果上报）。 */
    void dropLogs() {
        synchronized (lock) {
            logsDead = true;
            logs.clear();
        }
    }

    boolean isDropped() {
        synchronized (lock) {
            return dropped;
        }
    }

    int pendingLines() {
        synchronized (lock) {
            return logsDead ? 0 : logs.size();
        }
    }

    /** 上次推送日志成功（或首次推送）后，记录时间。 */
    void flushSucceeded() {
        synchronized (lock) {
            flushFailures = 0;
            lastFlushNanos = System.nanoTime();
            nextFlushNanos = lastFlushNanos;
        }
    }

    /** 上次推送日志失败：下次延长间隔后重试（翻倍，最多 30 秒）。 */
    void flushFailed(long flushIntervalNanos) {
        synchronized (lock) {
            if (flushFailures < 30) {
                flushFailures++;
            }
            long backoff = flushIntervalNanos << Math.min(flushFailures, 4);
            if (backoff > TimeUnit.SECONDS.toNanos(30)) {
                backoff = TimeUnit.SECONDS.toNanos(30);
            }
            nextFlushNanos = System.nanoTime() + backoff;
        }
    }

    /** 现在是否需要为本次执行推送日志：已到间隔，或已攒够行数。 */
    boolean flushDue(long now, long flushIntervalNanos, int flushLines) {
        synchronized (lock) {
            if (logsDead || logs.isEmpty()) {
                return false;
            }
            if (logs.size() >= flushLines) {
                return true;
            }
            if (now < nextFlushNanos) {
                return false;
            }
            return now - lastFlushNanos >= flushIntervalNanos;
        }
    }

    /**
     * 确定结果。以第一个到达的为准，之后的调用均返回 false。
     */
    boolean markFinished(String status, String result, String error) {
        synchronized (lock) {
            if (finished) {
                return false;
            }
            finished = true;
            this.status = status;
            this.result = LogFormat.clip(result, MAX_RESULT_BYTES);
            this.error = LogFormat.clip(error, MAX_ERROR_BYTES);
            // 系统时钟可能因校时回拨；结束时间不早于开始时间，中心才不会计算出负的耗时。
            long now = System.currentTimeMillis();
            finishedAt = now < ctx.startedEpochMillis ? startedAt : LogFormat.now();
            finishedNanos = System.nanoTime();
            logsClosed = true;
            return true;
        }
    }

    /** 取消：设置标记、中断任务线程。已结束的执行不中断（结果已确定，线程自行运行结束）。 */
    void cancel() {
        cancelled = true;
        Thread t = thread;
        if (t != null) {
            t.interrupt();
        }
    }

    boolean isFinished() {
        synchronized (lock) {
            return finished;
        }
    }

    long finishedNanos() {
        synchronized (lock) {
            return finishedNanos;
        }
    }

    /** 供中心查询状态的快照，包含全部键。 */
    Map<String, Object> statusView() {
        synchronized (lock) {
            Map<String, Object> m = new LinkedHashMap<>();
            m.put("status", status);
            m.put("result", result);
            m.put("error", error);
            m.put("startedAt", startedAt);
            m.put("finishedAt", finishedAt);
            return m;
        }
    }

    /** 上报结果的内容：logs 为本次随结果一起上报的行。 */
    Map<String, Object> reportBody(List<LogLine> lines) {
        synchronized (lock) {
            Map<String, Object> m = new LinkedHashMap<>();
            m.put("status", status);
            if (!result.isEmpty()) {
                m.put("result", result);
            }
            if (!error.isEmpty()) {
                m.put("error", error);
            }
            m.put("startedAt", startedAt);
            m.put("finishedAt", finishedAt);
            if (lines != null && !lines.isEmpty()) {
                List<Object> items = new ArrayList<>(lines.size());
                for (LogLine l : lines) {
                    items.add(l.toMap());
                }
                m.put("logs", items);
            }
            return m;
        }
    }

    /** 这些日志按请求体中的形式写出。 */
    static List<Object> toMaps(List<LogLine> lines) {
        List<Object> items = new ArrayList<>(lines.size());
        for (LogLine l : lines) {
            items.add(l.toMap());
        }
        return items;
    }

    /** 一行日志在请求体中占的字节数：JSON 加上分隔用的逗号。 */
    static int lineSize(LogLine l) {
        return Json.write(l.toMap()).getBytes(StandardCharsets.UTF_8).length + 1;
    }

    /** 一批日志在请求体中占的字节数（每行按带逗号计算，略多于实际值） */
    static int logSize(List<LogLine> lines) {
        int n = 0;
        for (LogLine l : lines) {
            n += lineSize(l);
        }
        return n;
    }

    /**
     * 从开头起一次请求最多能携带的行数：日志加上 base 字节的其余内容不超过 maxBytes。
     * 第一行就放不下时也返回 1，由中心去拒绝。
     */
    static int chunkSize(List<LogLine> lines, int base, int maxBytes) {
        int n = 0;
        int size = base;
        for (LogLine l : lines) {
            int s = lineSize(l);
            if (n > 0 && size + s > maxBytes) {
                break;
            }
            size += s;
            n++;
        }
        return n;
    }

    /**
     * 上报结果时携带的日志：日志加上 base 字节的其余内容放得下（不超过 maxBytes）时原样返回；
     * 放不下时保留开头和结尾各一部分，中间用一行 warn 说明省略了多少行。
     */
    static List<LogLine> fitForReport(List<LogLine> lines, int base, int maxBytes) {
        if (lines.isEmpty() || base + logSize(lines) <= maxBytes) {
            return lines;
        }
        // 说明行按最大的位数预留空间
        int budget = maxBytes - base - lineSize(omittedLine(lines.size(), lines.size(), lines.size()));
        int half = budget / 2;
        int head = 0;
        int size = 0;
        while (head < lines.size() && size + lineSize(lines.get(head)) <= half) {
            size += lineSize(lines.get(head));
            head++;
        }
        int tail = 0;
        while (tail < lines.size() - head && size + lineSize(lines.get(lines.size() - 1 - tail)) <= budget) {
            size += lineSize(lines.get(lines.size() - 1 - tail));
            tail++;
        }
        List<LogLine> out = new ArrayList<>(head + 1 + tail);
        out.addAll(lines.subList(0, head));
        out.add(omittedLine(lines.size() - head - tail, head, tail));
        out.addAll(lines.subList(lines.size() - tail, lines.size()));
        return out;
    }

    /** 说明中间省略了多少行日志的 warn 行：保留开头 head 行、结尾 tail 行。 */
    static LogLine omittedLine(int omitted, int head, int tail) {
        return new LogLine(LogFormat.now(), "warn",
                "中间省略 " + omitted + " 行日志（保留开头 " + head + " 行、结尾 " + tail + " 行）");
    }

    /** 任务代码可见的上下文 */
    final class RunContext implements JobContext {
        @Override
        public String jobName() {
            return jobName;
        }

        @Override
        public String param() {
            return param;
        }

        @Override
        public int attempt() {
            return attempt;
        }

        @Override
        public int shardIndex() {
            return shardIndex;
        }

        @Override
        public int shardTotal() {
            return shardTotal;
        }

        @Override
        public String runId() {
            return runId;
        }

        @Override
        public JobLogger logger() {
            return logger;
        }

        @Override
        public boolean isCancelled() {
            return cancelled;
        }

        @Override
        public void throwIfCancelled() throws JobCancelledException {
            if (cancelled) {
                throw new JobCancelledException();
            }
        }

        @Override
        public long deadlineMillis() {
            if (timeoutSec <= 0) {
                return 0L;
            }
            synchronized (lock) {
                return startedAt.isEmpty() ? 0L : startedEpochMillis + TimeUnit.SECONDS.toMillis(timeoutSec);
            }
        }

        private long startedEpochMillis;

        private final JobLogger logger = new JobLogger() {
            @Override
            public void info(String message, Object... keyValues) {
                Run.this.log("info", LogFormat.line(message, keyValues));
            }

            @Override
            public void warn(String message, Object... keyValues) {
                Run.this.log("warn", LogFormat.line(message, keyValues));
            }

            @Override
            public void error(String message, Object... keyValues) {
                Run.this.log("error", LogFormat.line(message, keyValues));
            }

            @Override
            public void debug(String message, Object... keyValues) {
                Run.this.log("debug", LogFormat.line(message, keyValues));
            }
        };
    }

    /** 一行日志 */
    static final class LogLine {
        final String at;
        final String level;
        final String message;

        LogLine(String at, String level, String message) {
            this.at = at;
            this.level = level;
            this.message = message;
        }

        Map<String, Object> toMap() {
            Map<String, Object> m = new LinkedHashMap<>();
            m.put("at", at);
            m.put("level", level);
            m.put("message", message);
            return m;
        }
    }
}
