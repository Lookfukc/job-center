package io.github.lookfukc.jobcenter;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * 一次执行的全部状态：日志缓冲、结果、错误、是否结束，以及交给任务代码的 {@link JobContext}。
 * 日志缓冲由一把锁保护；结束标记「先到先得」——超时、终止、正常返回、关闭只有一个能定结果。
 */
final class Run {
    /** 一行日志最多 8 KB。 */
    static final int MAX_LINE_BYTES = 8 << 10;
    /** 一次执行最多记 20000 行。 */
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
    /** 记的最低日志级别。 */
    private final int minLevel;
    /** 分片广播时是第几片、一共几片；不是分片广播的执行都是 0。 */
    private final int shardIndex;
    private final int shardTotal;
    final RegisteredJob job;
    final RunContext ctx = new RunContext();

    private final Object lock = new Object();
    /** 日志缓冲。推给中心失败会放回来，所以顺序要保住。 */
    private final List<LogLine> logs = new ArrayList<>();
    private boolean logsDead;
    /** 这次执行一共记了多少行（推出去的也算）：到上限后不再记。 */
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

    /** 取消标记：超时、被终止、执行器关闭时置 true，同时打断任务线程。 */
    volatile boolean cancelled;
    /** 日志不再单独推（结果报出去时一起带走）。 */
    volatile boolean logsClosed;
    /** 任务所在的线程，取消时打断它。 */
    volatile Thread thread;
    /** 任务线程整个收尾（包括报结果）之后才放行。 */
    final CountDownLatch done = new CountDownLatch(1);

    /** 最低级别是 info 的执行。 */
    Run(String runId, String app, RegisteredJob job, String jobName, String param, long timeoutSec, int attempt) {
        this(runId, app, job, jobName, param, timeoutSec, attempt, JobCenterSettings.levelRank("info"), 0, 0);
    }

    /**
     * minLevel 是记的最低日志级别，见 {@link JobCenterSettings#levelRank(String)}：低于它的日志不记、不报。
     * shardIndex、shardTotal 是分片广播的分片号，见 {@link JobContext#shardIndex()}。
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

    /** 记下开始时间。 */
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
     * 记一行（或多行：带换行的拆开）。一次执行总共到了 20000 行就不再记（推出去的也算），
     * 单行超过 8 KB 按字节截断。
     *
     * @return 记完之后缓冲里还有多少行没推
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

    /** 记了日志之后执行器要检查一下是不是该推了（执行器在跑任务前设）。 */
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

    /** 拿走最多 max 行（max ≤ 0 表示全部）。没有就返回空列表。 */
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

    /** 推送失败的行放回最前面，下次先推它们。 */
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

    /** 这些日志不要再推了（中心已经拒绝，或者已经随结果报出去了）。 */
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

    /** 上次推日志成功（或者第一次推）之后，记一下时间。 */
    void flushSucceeded() {
        synchronized (lock) {
            flushFailures = 0;
            lastFlushNanos = System.nanoTime();
            nextFlushNanos = lastFlushNanos;
        }
    }

    /** 上次推日志失败：下次隔久一点再试（翻倍，最多 30 秒）。 */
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

    /** 现在是不是该给这次执行推日志了：到了间隔，或者攒够了行数。 */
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
     * 定结果。第一个到的说了算，后面的都返回 false。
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
            // 系统时钟偶尔会被校时往回拨。结束时间不早于开始时间，中心那边才算不出负的耗时。
            long now = System.currentTimeMillis();
            finishedAt = now < ctx.startedEpochMillis ? startedAt : LogFormat.now();
            finishedNanos = System.nanoTime();
            logsClosed = true;
            return true;
        }
    }

    /** 取消：打标记、打断任务线程。已经结束的执行不打断（结果都定了，线程让它自己跑完）。 */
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

    /** 给中心查状态用的快照，键都在。 */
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

    /** 报结果的内容。logs 是这次要一起带走的行。 */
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

    /** 任务代码看到的上下文。 */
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

    /** 一行日志。 */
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
