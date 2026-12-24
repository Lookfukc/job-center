package io.github.lookfukc.jobcenter;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;
import org.springframework.context.SmartLifecycle;

/**
 * 执行器在 Spring 里的起停。phase 很靠后：所有 bean 都建好之后才启动，关闭时最先停，停的时候等任务收尾。
 * 没配 job-center.server 时不启动执行器，只打一行 WARN。
 */
final class JobCenterLifecycle implements SmartLifecycle {
    /**
     * 很靠后的 phase：应用自己的监听容器（phase 是 Integer.MAX_VALUE）先停、执行器后停，
     * 所以消息监听器收摊之后，还在跑的任务仍能用应用里的 bean。
     * Spring Boot 的 Web 容器是 Integer.MAX_VALUE - 1000：执行器比它小 1，Web 容器起来了才启动、
     * 它停止之前先停，关应用时任务收尾期间 HTTP 还是通的。
     * 容器 stop 之后又 start 时这里会再调 executor.start()：执行器停了可以重新启动，正在运行时 start 是空操作。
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
            log.warn("没有配置 job-center.server，job-center 执行器不启动（任务不会报给任何调度中心）");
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
