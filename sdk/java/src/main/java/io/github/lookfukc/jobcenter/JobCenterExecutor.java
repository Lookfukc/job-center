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
import java.util.concurrent.locks.ReentrantLock;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;

/**
 * 执行器：在自己的端口上接中心的 /run、/kill、/run/:id/status，按时报心跳，跑任务、推日志、报结果。
 * 日志攒够一批或到了间隔就单独推给中心，不等任务结束；结果和错误都会报回去，中心暂时联系不上时重试。
 *
 * <p>用法：构造（会校验配置）→ {@link #register(JobDefinition)} 登记任务 → {@link #start()} → {@link #stop()}。
 * 停了还能再启动（Spring 容器 stop 之后再 start 的时候用得上）；正在运行时不能再启动。
 * 所有线程都是守护线程，名字以 job-center- 开头。
 *
 * <p>这个类不依赖 Spring 容器，Spring 装配在 {@code JobCenterAutoConfiguration} 里。
 */
public final class JobCenterExecutor {
    /** 令牌所在的请求头。 */
    public static final String TOKEN_HEADER = CenterClient.TOKEN_HEADER;
    /** 中心发来的请求体最多读这么多。 */
    static final int MAX_REQUEST_BYTES = 1 << 20;
    /** 关闭时给每一次「没跑完」的执行报结果，最多花这么久。 */
    private static final Duration SHUTDOWN_REPORT_BUDGET = Duration.ofSeconds(5);

    /** 日志多久推一次。 */
    private Duration flushInterval = Duration.ofSeconds(2);
    /** 攒够多少行就推。 */
    private int flushLines = 64;
    /** 结束的执行留多久给中心查状态。 */
    private Duration keepFinished = Duration.ofMinutes(10);
    /** 内存里最多留多少次执行。 */
    private int maxKept = 1000;
    /** 结果报不出去时最多重试多久。 */
    private Duration reportTTL = Duration.ofHours(1);
    /** 心跳失败后多久重试。 */
    private Duration retryHeartbeat = Duration.ofSeconds(10);
    /** 中心没说间隔时按多久。 */
    private Duration defaultHeartbeat = Duration.ofSeconds(30);

    private final JobCenterSettings settings;
    private final Log log = LogFactory.getLog(JobCenterExecutor.class);
    /** 每次启动换一个新的（停的时候会把它关掉）。 */
    private CenterClient center;
    private final Object registryLock = new Object();
    private final TreeMap<String, RegisteredJob> jobs = new TreeMap<>();
    private final ConcurrentHashMap<String, Run> runs = new ConcurrentHashMap<>();
    /** 所有往中心发的 HTTP（推日志、报结果）都排这一个队：同一次执行的日志顺序才不会乱。 */
    private final ReentrantLock sendLock = new ReentrantLock();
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

    /** 建执行器。会校验配置（配了中心地址才校验），不合规直接抛 IllegalArgumentException。 */
    public JobCenterExecutor(JobCenterSettings settings) {
        if (settings == null) {
            throw new IllegalArgumentException("settings 不能是 null");
        }
        settings.validate();
        this.settings = settings;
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

    void setRetryHeartbeat(Duration d) {
        this.retryHeartbeat = d;
    }

    void setDefaultHeartbeat(Duration d) {
        this.defaultHeartbeat = d;
    }

    /** 现在心跳的间隔（中心上次说的，或者默认值）。 */
    Duration heartbeatInterval() {
        return heartbeatInterval;
    }

    private volatile Duration heartbeatInterval = Duration.ofSeconds(30);

    // ------------------------------------------------------------------ 任务

    /** 登记一个任务。名字重复抛 IllegalArgumentException。启动之后也能登记，下一次心跳就带上。 */
    public void register(JobDefinition job) {
        if (job == null) {
            throw new IllegalArgumentException("任务不能是 null");
        }
        register(RegisteredJob.fromDefinition(job, "JobDefinition"));
    }

    /** 已经登记的任务名，按字母排。 */
    public List<String> jobNames() {
        synchronized (registryLock) {
            return new ArrayList<>(jobs.keySet());
        }
    }

    /** 登记一个已经校验过的任务（Spring 那边扫出来的）。 */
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

    /** 报给中心的地址（host:port）。启动之后才有意义。 */
    public String address() {
        return address;
    }

    public boolean isRunning() {
        return running;
    }

    /** 启动：监听端口、起心跳。正在运行时再启动抛 IllegalStateException；停了之后可以再启动。 */
    public synchronized void start() {
        if (running) {
            throw new IllegalStateException("执行器已经在运行");
        }
        if (settings.server().isEmpty()) {
            // 没有中心地址就没有可报的心跳：让调用方别启动（Spring 装配里就是不启动、打一行 WARN），
            // 而不是起一个永远报不出去的执行器。
            throw new IllegalStateException("没有配置调度中心地址 job-center.server，执行器不能启动");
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

    /** 停止：不再接新执行，取消在跑的任务，等它们收尾并报结果，等不到的就按失败报。可以重复调。 */
    public void stop() {
        synchronized (this) {
            if (!running) {
                return;
            }
            running = false;
            closing = true;
        }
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
            log.info("执行器退出，等任务收尾 running=" + active.size() + " wait=" + settings.shutdownTimeout());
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
        // 等不到的：按失败报给中心，每次最多 5 秒
        for (Run r : unfinishedRuns()) {
            if (r.markFinished(Run.FAILED, "", "执行器关闭，任务没有跑完")) {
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

    /** 报给中心的地址：配置了 advertise 就用它；否则监听在某个网卡上就用那个网卡的 IP，监听所有网卡就挑第一个能用的。 */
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
     * 挑一个中心能访问到的本机 IPv4：第一个不是回环、不是链路本地地址的网卡 IP；都没有就 127.0.0.1。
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
            // 一个网卡都枚举不了就退回 127.0.0.1
        }
        return "127.0.0.1";
    }

    // ------------------------------------------------------------------ 心跳

    /** 心跳内容：应用、地址、显示名、版本、任务清单，以及这个应用在中心那边的设置。 */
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
        // 随心跳报上去的应用设置：没写的项不带，中心按默认值算
        Map<String, Object> app = new LinkedHashMap<>();
        app.put("autoCreate", settings.autoCreate());
        if (settings.retentionDays() != 0) {
            app.put("retentionDays", settings.retentionDays());
        }
        if (!settings.timezone().isEmpty()) {
            app.put("timezone", settings.timezone());
        }
        if (!settings.logLevel().isEmpty()) {
            app.put("logLevel", settings.logLevel());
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
                    log.info("调度中心重新连上 center=" + settings.server());
                }
                failing = 0;
                heartbeatInterval = sec <= 0 ? defaultHeartbeat : Duration.ofSeconds(sec);
                wait = jitter(heartbeatInterval);
            } catch (ApiException e) {
                failing++;
                if (failing == 1) {
                    log.warn("报心跳失败，稍后重试 center=" + settings.server() + " err=" + e.getMessage());
                } else {
                    log.debug("报心跳失败 center=" + settings.server() + " err=" + e.getMessage());
                }
                wait = retryHeartbeat;
            }
            if (!sleep(wait)) {
                return;
            }
        }
    }

    /** 间隔减掉 10% 再加 0 到 20% 的随机量，也就是 ±10%：别让所有执行器同一秒去报心跳。 */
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

    /** 清掉结束太久的执行，结束的最多留 maxKept 条。 */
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

    // ------------------------------------------------------------------ 推日志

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

    /** 攒够了行数就把推日志的线程叫醒，不用等满一个间隔。 */
    private void kick(Run r) {
        if (r.pendingLines() >= flushLines) {
            synchronized (flushSignal) {
                flushSignal.notifyAll();
            }
        }
    }

    /** 推一次。推上去了（或者没东西可推）返回 true；中心联系不上返回 false。 */
    private boolean flush(Run r) {
        sendLock.lock();
        try {
            if (r.logsClosed || r.isFinished()) {
                return true;
            }
            List<Run.LogLine> lines = r.takeLogs(flushLines);
            if (lines.isEmpty()) {
                return true;
            }
            List<Object> items = new ArrayList<>(lines.size());
            for (Run.LogLine l : lines) {
                items.add(l.toMap());
            }
            try {
                center.pushLogs(r.runId, items);
                r.flushSucceeded();
                return true;
            } catch (ApiException e) {
                if (e.isFinal()) {
                    logAbandoned("推日志", r, e);
                    r.dropLogs();
                    return true;
                }
                r.putBack(lines);
                r.flushFailed(flushInterval.toNanos());
                return false;
            }
        } finally {
            sendLock.unlock();
        }
    }

    // ------------------------------------------------------------------ 报结果

    /** 定结果并报给中心。第一个定结果的才算；后到的返回 false、什么都不做。 */
    private boolean finish(Run r, String status, String result, String error, boolean report) {
        if (!r.markFinished(status, result, error)) {
            return false;
        }
        if (report) {
            report(r, reportTTL);
        }
        return true;
    }

    /** 超时：定结果、打断任务线程，报结果放到线程池里（定时器线程不能卡在 HTTP 上）。 */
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
            // 执行器正在关闭：收尾那边只处理没结束的执行，这次已经定了结果，就在这报（最多 5 秒）
            report(r, SHUTDOWN_REPORT_BUDGET);
        }
    }

    /**
     * 报结果，带重试：第一次隔 1 秒，往后翻倍，最多 30 秒；中心明确拒绝、执行器关闭、或者超过 budget（默认 1 小时）就不报了。
     * 没推出去的日志跟着结果一起走。
     */
    private void report(Run r, Duration budget) {
        long start = System.nanoTime();
        long budgetNanos = budget.toNanos();
        long backoff = TimeUnit.SECONDS.toNanos(1);
        int attempt = 0;
        while (true) {
            long left = budgetNanos - (System.nanoTime() - start);
            if (left <= 0) {
                log.error("报结果失败，不再重试 runId=" + r.runId + " job=" + r.jobName + " err=等了 " + budget);
                return;
            }
            ApiException failure = null;
            List<Run.LogLine> lines;
            sendLock.lock();
            try {
                lines = r.takeLogs(0);
                try {
                    center.report(r.runId, r.reportBody(lines), TimeUnit.NANOSECONDS.toMillis(left));
                } catch (ApiException e) {
                    failure = e;
                }
                if (failure == null) {
                    r.dropLogs();
                } else {
                    r.putBack(lines);
                }
            } finally {
                sendLock.unlock();
            }
            if (failure == null) {
                if (attempt > 0) {
                    log.info("结果报给中心了 runId=" + r.runId + " job=" + r.jobName + " attempt=" + (attempt + 1));
                }
                return;
            }
            if (failure.isFinal()) {
                logAbandoned("报结果", r, failure);
                r.dropLogs();
                return;
            }
            if (closing || System.nanoTime() - r.finishedNanos() > reportTTL.toNanos()) {
                log.error("报结果失败，不再重试 runId=" + r.runId + " job=" + r.jobName + " err=" + failure.getMessage());
                return;
            }
            attempt++;
            String detail = " runId=" + r.runId + " job=" + r.jobName + " attempt=" + (attempt + 1) + " err=" + failure.getMessage();
            if (attempt <= 3) {
                log.warn("报结果失败，稍后重试" + detail);
            } else {
                log.debug("报结果失败" + detail);
            }
            long wait = Math.min(backoff, budgetNanos - (System.nanoTime() - start));
            if (wait <= 0) {
                log.error("报结果失败，不再重试 runId=" + r.runId + " job=" + r.jobName + " err=等了 " + budget);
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

    private void logAbandoned(String what, Run r, ApiException e) {
        if (e.isNotFound()) {
            log.debug(what + "放弃，中心不认识这次执行 runId=" + r.runId + " job=" + r.jobName);
        } else {
            log.error(what + "被中心拒绝，放弃 runId=" + r.runId + " job=" + r.jobName + " err=" + e.getMessage());
        }
    }

    /** 秒数写成 1s、1m30s、2h0m0s 这样的时长。 */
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

    // ------------------------------------------------------------------ 跑任务

    private void execute(final Run r) {
        r.thread = Thread.currentThread();
        r.kick = () -> kick(r);
        try {
            if (r.job == null || !r.app.equals(settings.app())) {
                finish(r, Run.FAILED, "", "执行器里没有这次执行对应的任务（应用 " + r.app + "，任务 " + r.jobName + "）", true);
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
                    // 超时、终止已经定了结果，这里不用再报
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
                // 超时、终止先到了，这个结果不采纳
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
            if (!settings.token().equals(ex.getRequestHeaders().getFirst(TOKEN_HEADER))) {
                drain(ex);
                reply(ex, 401, Json.write(errorBody(401, "执行器接入令牌不对")));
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
                reply(ex, 404, Json.write(errorBody(404, "执行器没有这个接口: " + method + " " + path)));
            }
        } catch (RuntimeException e) {
            log.warn("处理中心的请求出错 path=" + ex.getRequestURI().getPath() + " err=" + e.getMessage());
            try {
                reply(ex, 500, Json.write(errorBody(500, "执行器内部错误")));
            } catch (IOException ignored) {
                // 连接已经断了就不管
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
                    ? "runId 不合法" : "请求内容读不出来: " + e.getMessage())));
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
            reply(ex, 400, Json.write(errorBody(400, "请求内容读不出来: " + e.getMessage())));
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
            // 同一个 runId 来了第二次：按已收下处理，不跑两遍（协议 3.2）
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
            reply(ex, 400, Json.write(errorBody(400, "请求内容读不出来: " + e.getMessage())));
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
            reply(ex, 404, Json.write(errorBody(404, "执行器不认识这次执行")));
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
                throw new IOException("请求内容太大");
            }
            buf.write(chunk, 0, n);
        }
        return new String(buf.toByteArray(), StandardCharsets.UTF_8);
    }

    private static void drain(HttpExchange ex) {
        try {
            readBody(ex);
        } catch (IOException ignored) {
            // 丢弃即可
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
