package io.github.lookfukc.jobcenter;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;
import org.springframework.context.SmartLifecycle;

/**
 * 执行器在 Spring 中的启动与停止。phase 取较大值：所有 bean 创建完成后才启动，关闭时最先停止，停止时等待任务结束。
 * 未配置 job-center.server 时不启动执行器，只输出一行 WARN 日志。
 */
final class JobCenterLifecycle implements SmartLifecycle {
    /**
     * phase 取较大值：应用自身的监听容器（phase 为 Integer.MAX_VALUE）先停止、执行器后停止，
     * 因此消息监听器停止后，仍在运行的任务可以继续使用应用中的 bean。
     * Spring Boot 的 Web 容器 phase 为 Integer.MAX_VALUE - 1000：执行器比它小 1，在 Web 容器启动之后启动、
     * 在 Web 容器停止之前停止，关闭应用时任务结束期间 HTTP 仍然可用。
     * 容器 stop 之后再次 start 时会再次调用 executor.start()：执行器停止后可以重新启动，运行中调用 start 为空操作。
     */
    static final int PHASE = Integer.MAX_VALUE - 1001;

    private final Log log = LogFactory.getLog(JobCenterLifecycle.class);
    private final JobCenterExecutor executor;
    private final JobCenterSettings settings;
    private volatile boolean running;

    JobCenterLifecycle(JobCenterExecutor executor, JobCenterSettings settings) {
        this.executor = executor;
        this.settings = settings;
    }

    @Override
    public void start() {
        if (running) {
            return;
        }
        if (settings.server().isEmpty()) {
            log.warn("未配置 job-center.server，执行器不启动，任务不上报");
            return;
        }
        executor.start();
        running = true;
    }

    @Override
    public void stop() {
        if (!running) {
            return;
        }
        running = false;
        executor.stop();
    }

    @Override
    public void stop(Runnable callback) {
        try {
            stop();
        } finally {
            callback.run();
        }
    }

    @Override
    public boolean isRunning() {
        return running;
    }

    @Override
    public boolean isAutoStartup() {
        return true;
    }

    @Override
    public int getPhase() {
        return PHASE;
    }
}
