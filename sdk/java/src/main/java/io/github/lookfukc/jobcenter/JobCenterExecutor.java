package io.github.lookfukc.jobcenter;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.NetworkInterface;
import java.net.SocketException;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;

/**
 * 执行器：在自身端口上接收中心的 /run、/kill、/run/:id/status 请求，按时上报心跳，执行任务、推送日志、上报结果。
 * 日志凑满一批或到达间隔即单独推送给中心，不等待任务结束；结果和错误均会上报，中心暂时无法连接时重试。
 *
 * <p>用法：构造（会校验配置）→ {@link #register(JobDefinition)} 注册任务 → {@link #start()} → {@link #stop()}。
 * 停止后可再次启动（用于 Spring 容器 stop 之后再次 start 的场景）；运行中不支持再次启动。
 * 所有线程均为守护线程，名称以 job-center- 开头。
 *
 * <p>本类不依赖 Spring 容器，Spring 装配见 {@code JobCenterAutoConfiguration}。
 */
public final class JobCenterExecutor {
    /** 携带令牌的请求头 */
    public static final String TOKEN_HEADER = CenterClient.TOKEN_HEADER;
    /** 中心请求体的最大读取字节数 */
    static final int MAX_REQUEST_BYTES = 1 << 20;
    /** 关闭时为每个「未完成」的执行上报结果的总时长上限 */
    private static final Duration SHUTDOWN_REPORT_BUDGET = Duration.ofSeconds(5);

    /** 日志推送间隔 */
    private Duration flushInterval = Duration.ofSeconds(2);
    /** 触发推送的行数阈值 */
    private int flushLines = 64;
    /** 已结束的执行保留多久供中心查询状态。 */
    private Duration keepFinished = Duration.ofMinutes(10);
    /** 内存中最多保留的执行数 */
    private int maxKept = 1000;
    /** 结果上报失败时的最长重试时间 */
    private Duration reportTTL = Duration.ofHours(1);
    /** 单次推送日志、上报结果的请求体上限（字节），构造时由 job-center.max-report-size 与 max-report-unit 换算而来（默认 1 MB，中心限制 16 MB）。 */
    private int maxReportBytes = JobCenterSettings.DEFAULT_MAX_REPORT_BYTES;
    /** 心跳失败后的重试间隔 */
    private Duration retryHeartbeat = Duration.ofSeconds(10);
    /** 中心未指定间隔时使用的心跳间隔 */
    private Duration defaultHeartbeat = Duration.ofSeconds(30);

    private final JobCenterSettings settings;
    private final Log log = LogFactory.getLog(JobCenterExecutor.class);
    /** 每次启动时创建新的实例（停止时关闭）。 */
    private CenterClient center;
    private final Object registryLock = new Object();
    private final TreeMap<String, RegisteredJob> jobs = new TreeMap<>();
    private final ConcurrentHashMap<String, Run> runs = new ConcurrentHashMap<>();
    private final Object flushSignal = new Object();
    private static final SecureRandom RANDOM = new SecureRandom();

    private volatile boolean running;
    private volatile boolean closing;
    private HttpServer server;
    private ExecutorService httpPool;
    private ExecutorService runPool;
    private ScheduledExecutorService timer;
    private Thread heartbeatThread;
    private Thread flusherThread;
    private String address;

    /** 创建执行器。会校验配置（配置了中心地址时才校验），不合规时直接抛出 IllegalArgumentException。 */
    public JobCenterExecutor(JobCenterSettings settings) {
        if (settings == null) {
            throw new IllegalArgumentException("settings 不得为 null");
        }
        settings.validate();
        this.settings = settings;
        this.maxReportBytes = settings.maxReportBytes();
        this.center = new CenterClient(settings.server(), settings.token());
    }

    // ------------------------------------------------------------------ 可调参数（测试用）

    void setFlushInterval(Duration d) {
        this.flushInterval = d;
    }

    void setFlushLines(int n) {
        this.flushLines = n;
    }

    void setKeepFinished(Duration d) {
        this.keepFinished = d;
    }

    void setMaxKept(int n) {
        this.maxKept = n;
    }

    void setReportTTL(Duration d) {
        this.reportTTL = d;
    }

    void setMaxReportBytes(int n) {
        this.maxReportBytes = n;
    }

    void setRetryHeartbeat(Duration d) {
        this.retryHeartbeat = d;
    }

    void setDefaultHeartbeat(Duration d) {
        this.defaultHeartbeat = d;
    }

    /** 当前心跳间隔（中心上次指定的值或默认值） */
    Duration heartbeatInterval() {
        return heartbeatInterval;
    }

    private volatile Duration heartbeatInterval = Duration.ofSeconds(30);

    // ------------------------------------------------------------------ 任务

    /** 注册一个任务。名称重复时抛出 IllegalArgumentException。启动后也可注册，下一次心跳即携带。 */
    public void register(JobDefinition job) {
        if (job == null) {
            throw new IllegalArgumentException("任务不得为 null");
        }
        register(RegisteredJob.fromDefinition(job, "JobDefinition"));
    }

    /** 已注册的任务名，按字母排序。 */
    public List<String> jobNames() {
        synchronized (registryLock) {
            return new ArrayList<>(jobs.keySet());
        }
    }

    /** 注册一个已校验的任务（由 Spring 扫描得到）。 */
    void register(RegisteredJob job) {
        synchronized (registryLock) {
            RegisteredJob old = jobs.get(job.name);
            if (old != null) {
                throw new IllegalArgumentException("任务 " + job.name + " 重复注册（" + old.source + " 和 " + job.source + "）");
            }
            jobs.put(job.name, job);
        }
    }

    private List<RegisteredJob> snapshotJobs() {
        synchronized (registryLock) {
            return new ArrayList<>(jobs.values());
        }
    }

    private RegisteredJob lookup(String name) {
        synchronized (registryLock) {
            return jobs.get(name);
        }
    }

    // ------------------------------------------------------------------ 生命周期

    /** 上报给中心的地址（host:port），启动后有效。 */
    public String address() {
        return address;
    }

    public boolean isRunning() {
        return running;
    }

    /** 启动：监听端口、启动心跳。运行中再次启动抛出 IllegalStateException；停止后可再次启动。 */
    public synchronized void start() {
        if (running) {
            throw new IllegalStateException("执行器已经在运行");
        }
        if (settings.server().isEmpty()) {
            // 未配置中心地址时无心跳可上报：要求调用方不启动（Spring 装配中不启动并输出一行 WARN），
            // 而非启动一个始终无法上报的执行器。
            throw new IllegalStateException("未配置调度中心地址 job-center.server，执行器无法启动");
        }
        settings.validate();
        int port = settings.port();
        try {
            HttpServer created = HttpServer.create(bindAddress(settings.bind(), port), 0);
            server = created;
        } catch (IOException e) {
            throw new IllegalStateException("执行器监听 " + settings.bind() + ":" + port + " 失败: " + e.getMessage(), e);
        }
        running = true;
        closing = false;
        center = new CenterClient(settings.server(), settings.token());
        server.createContext("/", this::handle);
        httpPool = Executors.newFixedThreadPool(8, CenterClient.daemonFactory("job-center-http"));
        server.setExecutor(httpPool);
        server.start();
        int actualPort = server.getAddress().getPort();
        address = resolveAddress(actualPort);
        runPool = Executors.newCachedThreadPool(CenterClient.daemonFactory("job-center-run"));
        timer = Executors.newSingleThreadScheduledExecutor(CenterClient.daemonFactory("job-center-timer"));
        heartbeatThread = new Thread(this::heartbeatLoop, "job-center-heartbeat");
        heartbeatThread.setDaemon(true);
        heartbeatThread.start();
        flusherThread = new Thread(this::flushLoop, "job-center-log-flusher");
        flusherThread.setDaemon(true);
        flusherThread.start();
        log.info("执行器已启动 app=" + settings.app() + " center=" + settings.server() + " address=" + address
                + " jobs=" + snapshotJobs().size());
    }

    /**
     * 停止：不再接收新执行，取消运行中的任务，等待其结束并上报结果，超时未结束的按失败上报。可重复调用。
     * 关闭开始后不再推送日志，正在推送的请求立即断开（它们持有的锁随即释放，结果上报不会被卡住的推送拖住）。
     */
    public void stop() {
        synchronized (this) {
            if (!running) {
                return;
            }
            running = false;
            closing = true;
        }
        center.stopPushes();
        Thread hb = heartbeatThread;
        if (hb != null) {
            hb.interrupt();
        }
        HttpServer s = server;
        if (s != null) {
            s.stop(1);
        }
        ExecutorService http = httpPool;
        if (http != null) {
            http.shutdownNow();
        }
        Thread fl = flusherThread;
        if (fl != null) {
            fl.interrupt();
        }
        ScheduledExecutorService t = timer;
        if (t != null) {
            t.shutdownNow();
        }
        joinQuietly(hb, 1000);
        joinQuietly(fl, 1000);
        List<Run> active = unfinishedRuns();
        if (!active.isEmpty()) {
            log.info("执行器停止，等待任务结束 running=" + active.size() + " wait=" + settings.shutdownTimeout());
        }
        for (Run r : active) {
            r.cancel();
        }
        long deadline = System.nanoTime() + settings.shutdownTimeout().toNanos();
        for (Run r : active) {
            long left = deadline - System.nanoTime();
            if (left <= 0) {
                break;
            }
            try {
                r.done.await(left, TimeUnit.NANOSECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                break;
            }
        }
        // 等待超时仍未结束的任务：按失败上报给中心，每次最多 5 秒
        for (Run r : unfinishedRuns()) {
            if (r.markFinished(Run.FAILED, "", "执行器关闭，任务未执行完成")) {
                report(r, SHUTDOWN_REPORT_BUDGET);
            }
        }
        ExecutorService pool = runPool;
        if (pool != null) {
            pool.shutdownNow();
        }
        center.close();
        synchronized (flushSignal) {
            flushSignal.notifyAll();
        }
        log.info("执行器已停止 app=" + settings.app() + " address=" + address);
    }

    private static void joinQuietly(Thread t, long millis) {
        if (t == null || t == Thread.currentThread()) {
            return;
        }
        try {
            t.join(millis);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    private List<Run> unfinishedRuns() {
        List<Run> out = new ArrayList<>();
        for (Run r : runs.values()) {
            if (!r.isFinished()) {
                out.add(r);
            }
        }
        return out;
    }

    private static InetSocketAddress bindAddress(String bind, int port) {
        if (bind == null || bind.isEmpty()) {
            return new InetSocketAddress(port);
        }
        return new InetSocketAddress(bind, port);
    }

    /** 上报给中心的地址：配置了 advertise 时使用它；否则监听指定网卡时使用该网卡的 IP，监听所有网卡时取第一个可用的。 */
    private String resolveAddress(int actualPort) {
        String adv = settings.advertise();
        if (!adv.isEmpty()) {
            return adv;
        }
        String host = settings.bind();
        if (host.isEmpty() || "0.0.0.0".equals(host) || "::".equals(host) || "*".equals(host)) {
            host = detectHost();
        }
        return formatHostPort(host, actualPort);
    }

    private static String formatHostPort(String host, int port) {
        return host.indexOf(':') >= 0 ? "[" + host + "]:" + port : host + ":" + port;
    }

    /**
     * 选择一个中心可访问的本机 IPv4：第一个非回环、非链路本地地址的网卡 IP；均不存在时为 127.0.0.1。
     */
    static String detectHost() {
        try {
            Enumeration<NetworkInterface> ifaces = NetworkInterface.getNetworkInterfaces();
            while (ifaces != null && ifaces.hasMoreElements()) {
                NetworkInterface n = ifaces.nextElement();
                try {
                    if (!n.isUp() || n.isLoopback()) {
                        continue;
                    }
                } catch (SocketException e) {
                    continue;
                }
                Enumeration<InetAddress> addrs = n.getInetAddresses();
                while (addrs.hasMoreElements()) {
                    InetAddress a = addrs.nextElement();
                    if (a instanceof Inet4Address && !a.isLoopbackAddress() && !a.isLinkLocalAddress()) {
                        return a.getHostAddress();
                    }
                }
            }
        } catch (SocketException e) {
            // 无法枚举任何网卡时回退到 127.0.0.1
        }
        return "127.0.0.1";
    }

    // ------------------------------------------------------------------ 心跳

    /** 心跳内容：应用、地址、显示名、版本、任务清单，以及应用在中心的设置。 */
    private Map<String, Object> heartbeatPayload() {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("app", settings.app());
        m.put("address", address);
        if (!settings.instanceName().isEmpty()) {
            m.put("name", settings.instanceName());
        }
        if (!settings.version().isEmpty()) {
            m.put("version", settings.version());
        }
        m.put("jobs", RegisteredJob.specs(snapshotJobs()));
        // 随心跳上报的应用设置：未配置的项不携带，中心按默认值处理
        Map<String, Object> app = new LinkedHashMap<>();
        app.put("autoCreate", settings.autoCreate());
        if (settings.retentionDays() != 0) {
            app.put("retentionDays", settings.retentionDays());
        }
        if (!settings.timezone().isEmpty()) {
            app.put("timezone", settings.timezone());
        }
        m.put("settings", app);
        return m;
    }

    private void heartbeatLoop() {
        int failing = 0;
        while (!closing) {
            prune();
            Duration wait;
            try {
                long sec = center.heartbeat(heartbeatPayload());
                if (failing > 0) {
                    log.info("已重新连接调度中心 center=" + settings.server());
                }
                failing = 0;
                heartbeatInterval = sec <= 0 ? defaultHeartbeat : Duration.ofSeconds(sec);
                wait = jitter(heartbeatInterval);
            } catch (ApiException e) {
                failing++;
                if (failing == 1) {
                    log.warn("心跳上报失败，稍后重试 center=" + settings.server() + " err=" + e.getMessage());
                } else {
                    log.debug("心跳上报失败 center=" + settings.server() + " err=" + e.getMessage());
                }
                wait = retryHeartbeat;
            }
            if (!sleep(wait)) {
                return;
            }
        }
    }

    /** 间隔减去 10% 后再加 0 到 20% 的随机量，即 ±10%：避免所有执行器在同一时刻上报心跳。 */
    static Duration jitter(Duration d) {
        long nanos = d.toNanos();
        long tenth = nanos / 10;
        long min = nanos - tenth;
        return Duration.ofNanos(min + (long) (RANDOM.nextDouble() * (2 * tenth)));
    }

    private boolean sleep(Duration d) {
        try {
            Thread.sleep(Math.max(1, d.toMillis()));
        } catch (InterruptedException e) {
            return false;
        }
        return !closing;
    }

    /** 清理结束时间过长的执行，已结束的最多保留 maxKept 条。 */
    private void prune() {
        long cutoff = System.nanoTime() - keepFinished.toNanos();
        List<Run> finished = new ArrayList<>();
        for (Run r : runs.values()) {
            if (r.isFinished() && r.finishedNanos() < cutoff) {
                finished.add(r);
            }
        }
        for (Run r : finished) {
            runs.remove(r.runId);
        }
        List<Run> still = new ArrayList<>();
        for (Run r : runs.values()) {
            if (r.isFinished()) {
                still.add(r);
            }
        }
        if (still.size() > maxKept) {
            Collections.sort(still, (a, b) -> Long.compare(a.finishedNanos(), b.finishedNanos()));
            for (int i = 0; i < still.size() - maxKept; i++) {
                runs.remove(still.get(i).runId);
            }
        }
    }

    // ------------------------------------------------------------------ 推送日志

    private void flushLoop() {
        while (!closing) {
            synchronized (flushSignal) {
                try {
                    flushSignal.wait(Math.max(1, flushInterval.toMillis()));
                } catch (InterruptedException e) {
                    return;
                }
            }
            if (closing) {
                return;
            }
            for (Run r : runs.values()) {
                int guard = 0;
                while (!closing && guard++ < 100 && r.flushDue(System.nanoTime(), flushInterval.toNanos(), flushLines)) {
                    if (!flush(r)) {
                        break;
                    }
                }
            }
        }
    }

    /** 行数达到阈值时唤醒推送日志的线程，无需等待一个完整间隔。 */
    private void kick(Run r) {
        if (r.pendingLines() >= flushLines) {
            synchronized (flushSignal) {
                flushSignal.notifyAll();
            }
        }
    }

    /** 推送一次。推送成功（或无待推送内容）返回 true；无法连接中心或执行器正在关闭返回 false。 */
    private boolean flush(Run r) {
        if (closing) {
            return false;
        }
        boolean locked = false;
        try {
            // 只与同一次执行的上报结果互斥；执行器停止时本线程被中断，不再等待
            r.sendLock.lockInterruptibly();
            locked = true;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return false;
        }
        try {
            if (closing || r.logsClosed || r.isFinished()) {
                return true;
            }
            List<Run.LogLine> lines = r.takeLogs(flushLines);
            if (lines.isEmpty()) {
                return true;
            }
            try {
                center.pushLogs(r.runId, Run.toMaps(lines));
                r.flushSucceeded();
                return true;
            } catch (ApiException e) {
                if (e.isFinal()) {
                    logAbandoned("推送日志", r, e);
                    r.dropLogs();
                    return true;
                }
                r.putBack(lines);
                r.flushFailed(flushInterval.toNanos());
                return false;
            }
        } finally {
            if (locked) {
                r.sendLock.unlock();
            }
        }
    }

    // ------------------------------------------------------------------ 上报结果

    /** 确定结果并上报给中心。以第一个确定结果的调用为准；之后的调用返回 false，不做任何处理。 */
    private boolean finish(Run r, String status, String result, String error, boolean report) {
        if (!r.markFinished(status, result, error)) {
            return false;
        }
        if (report) {
            report(r, reportTTL);
        }
        return true;
    }

    /** 超时：确定结果、中断任务线程，上报结果交给线程池执行（定时器线程不能阻塞在 HTTP 上）。 */
    private void onTimeout(final Run r) {
        if (!r.markFinished(Run.FAILED, "", "执行超时（" + goDuration(r.timeoutSec) + "），已取消")) {
            return;
        }
        r.cancel();
        dispatchReport(r);
    }

    private void dispatchReport(final Run r) {
        try {
            runPool.execute(() -> report(r, reportTTL));
        } catch (RejectedExecutionException e) {
            // 执行器正在关闭：收尾逻辑只处理未结束的执行，本次已确定结果，在此上报（最多 5 秒）
            report(r, SHUTDOWN_REPORT_BUDGET);
        }
    }

    /**
     * 上报结果，带重试：首次等待 1 秒，之后翻倍，最多 30 秒；中心明确拒绝、执行器关闭或超过 budget（默认 1 小时）时停止上报。
     * 未推送的日志随结果一起上报。等待本次执行的日志推送让出（同一把锁）的时间计入 budget，不会无限等。
     */
    private void report(Run r, Duration budget) {
        long start = System.nanoTime();
        long budgetNanos = budget.toNanos();
        long backoff = TimeUnit.SECONDS.toNanos(1);
        int attempt = 0;
        while (true) {
            long left = budgetNanos - (System.nanoTime() - start);
            if (left <= 0) {
                log.error("结果上报失败，停止重试 runId=" + r.runId + " job=" + r.jobName + " err=已等待 " + budget);
                return;
            }
            boolean locked = false;
            try {
                locked = r.sendLock.tryLock(left, TimeUnit.NANOSECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                log.error("结果上报失败，停止重试 runId=" + r.runId + " job=" + r.jobName + " err=等待日志推送结束时被中断");
                return;
            }
            if (!locked) {
                log.error("结果上报失败，停止重试 runId=" + r.runId + " job=" + r.jobName + " err=已等待 " + budget);
                return;
            }
            ApiException failure;
            try {
                List<Run.LogLine> lines = r.takeLogs(0);
                failure = sendReport(r, lines, budgetNanos - (System.nanoTime() - start));
                if (failure == null) {
                    r.dropLogs();
                }
            } finally {
                r.sendLock.unlock();
            }
            if (failure == null) {
                if (attempt > 0) {
                    log.info("结果已上报中心 runId=" + r.runId + " job=" + r.jobName + " attempt=" + (attempt + 1));
                }
                return;
            }
            if (failure.isFinal()) {
                logAbandoned("上报结果", r, failure);
                r.dropLogs();
                return;
            }
            if (closing || System.nanoTime() - r.finishedNanos() > reportTTL.toNanos()) {
                log.error("结果上报失败，停止重试 runId=" + r.runId + " job=" + r.jobName + " err=" + failure.getMessage());
                return;
            }
            attempt++;
            String detail = " runId=" + r.runId + " job=" + r.jobName + " attempt=" + (attempt + 1) + " err=" + failure.getMessage();
            if (attempt <= 3) {
                log.warn("结果上报失败，稍后重试" + detail);
            } else {
                log.debug("结果上报失败" + detail);
            }
            long wait = Math.min(backoff, budgetNanos - (System.nanoTime() - start));
            if (wait <= 0) {
                log.error("结果上报失败，停止重试 runId=" + r.runId + " job=" + r.jobName + " err=已等待 " + budget);
                return;
            }
            try {
                Thread.sleep(Math.max(1, TimeUnit.NANOSECONDS.toMillis(wait)));
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return;
            }
            if (closing) {
                return;
            }
            backoff = Math.min(backoff * 2, TimeUnit.SECONDS.toNanos(30));
        }
    }

    /**
     * 发送终报，返回失败原因（成功为 null）。未推送的日志加上其余内容超过 maxReportBytes 时一次请求放不下：
     * 先把它们从开头起分批推送给中心（每批不超过 maxReportBytes），推不完或推送不了的日志随终报发送，
     * 由 {@link Run#fitForReport} 保留开头和结尾各一部分、中间用一行说明代替；中心明确拒绝这些日志时放弃日志，结果照常上报。
     * 终报失败时把尚未推送的行全部放回缓冲（分批推送成功的行已在中心，不再重发），下次重试重新分批推送：
     * 这次终报里被省略的中间那段因此也不会丢。
     */
    private ApiException sendReport(Run r, List<Run.LogLine> lines, long budgetNanos) {
        long start = System.nanoTime();
        int base = reportBaseBytes(r);
        List<Run.LogLine> rest = lines;
        while (!rest.isEmpty() && base + Run.logSize(rest) > maxReportBytes) {
            long left = budgetNanos - (System.nanoTime() - start);
            if (left <= 0) {
                break;
            }
            int n = Run.chunkSize(rest, base, maxReportBytes);
            List<Run.LogLine> batch = new ArrayList<>(rest.subList(0, n));
            try {
                center.pushLogs(r.runId, Run.toMaps(batch), TimeUnit.NANOSECONDS.toMillis(left));
            } catch (ApiException e) {
                if (e.isFinal()) {
                    // 中心拒绝这些日志（如执行不存在）：与推送失败的处理一致，放弃日志，结果照常上报
                    logAbandoned("推送日志", r, e);
                    r.dropLogs();
                    rest = Collections.emptyList();
                    break;
                }
                log.warn("日志分批推送失败，上报结果时只携带放得下的部分 runId=" + r.runId + " job=" + r.jobName
                        + " err=" + e.getMessage());
                break;
            }
            rest = rest.subList(n, rest.size());
        }
        List<Run.LogLine> carried = Run.fitForReport(rest, base, maxReportBytes);
        try {
            center.report(r.runId, r.reportBody(carried),
                    TimeUnit.NANOSECONDS.toMillis(Math.max(1, budgetNanos - (System.nanoTime() - start))));
            return null;
        } catch (ApiException e) {
            // 放回的是尚未推送的全部行，而不是随终报携带的开头和结尾：中间被省略的那段下次还在
            r.putBack(rest);
            return e;
        }
    }

    /** 上报结果的请求体中除日志以外的字节数（含 logs 键和方括号） */
    private static int reportBaseBytes(Run r) {
        // 没有日志时 reportBody 不带 logs 键，补上 ,"logs":[] 的长度
        return Json.write(r.reportBody(Collections.emptyList())).getBytes(StandardCharsets.UTF_8).length + ",\"logs\":[]".length();
    }

    private void logAbandoned(String what, Run r, ApiException e) {
        if (e.isNotFound()) {
            log.debug(what + "已放弃，中心不存在该执行 runId=" + r.runId + " job=" + r.jobName);
        } else {
            log.error(what + "被中心拒绝，已放弃 runId=" + r.runId + " job=" + r.jobName + " err=" + e.getMessage());
        }
    }

    /** 将秒数写成 1s、1m30s、2h0m0s 形式的时长。 */
    static String goDuration(long sec) {
        if (sec < 60) {
            return sec + "s";
        }
        long h = sec / 3600;
        long m = (sec % 3600) / 60;
        long s = sec % 60;
        if (h > 0) {
            return h + "h" + m + "m" + s + "s";
        }
        return s == 0 ? m + "m0s" : m + "m" + s + "s";
    }

    // ------------------------------------------------------------------ 执行任务

    private void execute(final Run r) {
        r.thread = Thread.currentThread();
        r.kick = () -> kick(r);
        try {
            if (r.job == null || !r.app.equals(settings.app())) {
                finish(r, Run.FAILED, "", "执行器中不存在该执行对应的任务（应用 " + r.app + "，任务 " + r.jobName + "）", true);
                return;
            }
            r.started();
            ScheduledFuture<?> timeout = null;
            if (r.timeoutSec > 0) {
                timeout = timer.schedule(() -> onTimeout(r), r.timeoutSec, TimeUnit.SECONDS);
            }
            String result;
            try {
                result = r.job.invoke(r.ctx);
            } catch (Throwable t) {
                if (timeout != null) {
                    timeout.cancel(false);
                }
                if (r.isFinished()) {
                    // 超时、终止已确定结果，此处不再上报
                    return;
                }
                boolean cancelled = t instanceof JobCancelledException
                        || (t instanceof InterruptedException && r.cancelled);
                if (cancelled) {
                    finish(r, Run.FAILED, "", "任务被取消", true);
                } else {
                    r.log("error", LogFormat.stackTrace(t));
                    finish(r, Run.FAILED, "", LogFormat.describeError(t), true);
                }
                return;
            }
            if (timeout != null) {
                timeout.cancel(false);
            }
            if (r.isFinished()) {
                // 超时、终止已先确定结果，该结果不被采纳
                return;
            }
            finish(r, Run.SUCCESS, result, "", true);
        } finally {
            r.done.countDown();
        }
    }

    // ------------------------------------------------------------------ HTTP

    private void handle(HttpExchange ex) throws IOException {
        try {
            String path = ex.getRequestURI().getPath();
            String method = ex.getRequestMethod();
            if ("GET".equals(method) && "/healthz".equals(path)) {
                reply(ex, 200, "{\"status\":\"ok\"}");
                return;
            }
            if (!CenterClient.tokenMatches(settings.token(), ex.getRequestHeaders().getFirst(TOKEN_HEADER))) {
                drain(ex);
                reply(ex, 401, Json.write(errorBody(401, "执行器令牌无效")));
                return;
            }
            if ("POST".equals(method) && "/run".equals(path)) {
                serveRun(ex);
            } else if ("POST".equals(method) && "/kill".equals(path)) {
                serveKill(ex);
            } else if ("GET".equals(method) && path.startsWith("/run/") && path.endsWith("/status")) {
                serveStatus(ex, path.substring(5, path.length() - 7));
            } else {
                drain(ex);
                reply(ex, 404, Json.write(errorBody(404, "执行器不支持该接口: " + method + " " + path)));
            }
        } catch (RuntimeException e) {
            log.warn("处理中心请求失败 path=" + ex.getRequestURI().getPath() + " err=" + e.getMessage());
            try {
                reply(ex, 500, Json.write(errorBody(500, "执行器内部错误")));
            } catch (IOException ignored) {
                // 连接已断开时忽略
            }
        } finally {
            ex.close();
        }
    }

    private void serveRun(HttpExchange ex) throws IOException {
        String text;
        try {
            text = readBody(ex);
        } catch (IOException e) {
            reply(ex, 400, Json.write(errorBody(400, e.getMessage())));
            return;
        }
        Map<String, Object> req;
        String runId;
        try {
            req = Json.parseObject(text);
            runId = Json.string(req, "runId");
            if (!JobCenterSettings.isValidRunId(runId)) {
                throw new IllegalArgumentException("runId 不合法");
            }
        } catch (RuntimeException e) {
            reply(ex, 400, Json.write(errorBody(400, e.getMessage() != null && "runId 不合法".equals(e.getMessage())
                    ? "runId 不合法" : "请求内容无法解析: " + e.getMessage())));
            return;
        }
        String app = orEmpty(Json.string(req, "app"));
        String jobName = orEmpty(Json.string(req, "jobName"));
        String param = orEmpty(Json.string(req, "param"));
        long timeoutSec;
        int attempt;
        int shardIndex;
        int shardTotal;
        try {
            timeoutSec = Math.max(0, Json.integral(req, "timeoutSec", 0));
            attempt = (int) Math.min(Integer.MAX_VALUE, Math.max(0, Json.integral(req, "attempt", 0)));
            shardIndex = (int) Math.min(Integer.MAX_VALUE, Math.max(0, Json.integral(req, "shardIndex", 0)));
            shardTotal = (int) Math.min(Integer.MAX_VALUE, Math.max(0, Json.integral(req, "shardTotal", 0)));
        } catch (RuntimeException e) {
            reply(ex, 400, Json.write(errorBody(400, "请求内容无法解析: " + e.getMessage())));
            return;
        }
        if (closing) {
            reply(ex, 409, Json.write(errorBody(409, "执行器正在关闭")));
            return;
        }
        prune();
        Run r = new Run(runId, app, lookup(jobName), jobName, param, timeoutSec, attempt, settings.minLevel(), shardIndex, shardTotal);
        Run previous = runs.putIfAbsent(runId, r);
        if (previous != null) {
            // 同一 runId 重复到达：按已接收处理，不重复执行（协议 3.2）
            reply(ex, 200, "{\"accepted\":true}");
            return;
        }
        try {
            runPool.execute(() -> execute(r));
        } catch (RejectedExecutionException e) {
            runs.remove(runId, r);
            reply(ex, 409, Json.write(errorBody(409, "执行器正在关闭")));
            return;
        }
        reply(ex, 200, "{\"accepted\":true}");
    }

    private void serveKill(HttpExchange ex) throws IOException {
        String runId = "";
        try {
            Map<String, Object> req = Json.parseObject(readBody(ex));
            runId = orEmpty(Json.string(req, "runId"));
        } catch (RuntimeException e) {
            reply(ex, 400, Json.write(errorBody(400, "请求内容无法解析: " + e.getMessage())));
            return;
        } catch (IOException e) {
            reply(ex, 400, Json.write(errorBody(400, e.getMessage())));
            return;
        }
        Run r = runs.get(runId);
        boolean killed = r != null && r.markFinished(Run.FAILED, "", "已被终止");
        if (killed) {
            r.cancel();
        }
        reply(ex, 200, killed ? "{\"killed\":true}" : "{\"killed\":false}");
    }

    private void serveStatus(HttpExchange ex, String runId) throws IOException {
        Run r = runId.isEmpty() ? null : runs.get(runId);
        if (r == null) {
            reply(ex, 404, Json.write(errorBody(404, "执行器中不存在该执行")));
            return;
        }
        reply(ex, 200, Json.write(r.statusView()));
    }

    private static String orEmpty(String s) {
        return s == null ? "" : s;
    }

    private static Map<String, Object> errorBody(int code, String msg) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("code", code);
        m.put("msg", msg);
        return m;
    }

    private static String readBody(HttpExchange ex) throws IOException {
        InputStream in = ex.getRequestBody();
        ByteArrayOutputStream buf = new ByteArrayOutputStream();
        byte[] chunk = new byte[4096];
        int n;
        while ((n = in.read(chunk)) != -1) {
            if (buf.size() + n > MAX_REQUEST_BYTES) {
                throw new IOException("请求内容过大");
            }
            buf.write(chunk, 0, n);
        }
        return new String(buf.toByteArray(), StandardCharsets.UTF_8);
    }

    private static void drain(HttpExchange ex) {
        try {
            readBody(ex);
        } catch (IOException ignored) {
            // 丢弃请求体，忽略异常
        }
    }

    private static void reply(HttpExchange ex, int code, String body) throws IOException {
        byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", "application/json; charset=utf-8");
        if ("HEAD".equals(ex.getRequestMethod())) {
            ex.sendResponseHeaders(code, -1);
            return;
        }
        ex.sendResponseHeaders(code, bytes.length == 0 ? -1 : bytes.length);
        if (bytes.length > 0) {
            try (OutputStream out = ex.getResponseBody()) {
                out.write(bytes);
            }
        }
    }
}
