package io.github.lookfukc.jobcenter;

import org.springframework.beans.factory.config.ConfigurableListableBeanFactory;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Condition;
import org.springframework.context.annotation.Conditional;
import org.springframework.context.annotation.Configuration;
import org.springframework.core.env.Environment;

/**
 * 自动配置。同时注册在 META-INF/spring.factories 和
 * META-INF/spring/org.springframework.boot.autoconfigure.AutoConfiguration.imports 两处，
 * 因此 Spring Boot 2.x、3.x、4.x 均可加载。
 *
 * <p>本类只使用 Spring Framework 的注解，不引用任何 {@code org.springframework.boot.*} 的类：Boot 2 到 3 将 javax 替换为 jakarta，
 * 多个类的包路径也已变更，引用后无法用一个 jar 兼容全部版本。配置从 {@link Environment} 读取，
 * 因此 {@code JOB_CENTER_SERVER} 等环境变量同样生效。
 *
 * <p>装配以下四个 bean：
 * <ol>
 * <li>{@link JobCenterSettings}：配置；配置了中心地址时进行校验，校验失败则应用启动失败；</li>
 * <li>{@link JobCenterExecutor}：执行器；</li>
 * <li>{@link JobScanner}：所有单例创建完成后扫描 bean，将 {@link JobCenterJob} 方法和 {@link JobDefinition} bean 注册到执行器；</li>
 * <li>{@link JobCenterLifecycle}：最后启动、最先停止；负责启动执行器、上报心跳，关闭时等待任务结束。</li>
 * </ol>
 */
@Configuration
@Conditional(JobCenterEnabledCondition.class)
public class JobCenterAutoConfiguration {

    @Bean
    public static JobCenterSettings jobCenterSettings(Environment env) {
        return JobCenterSettings.fromEnvironment(env);
    }

    @Bean
    public JobCenterExecutor jobCenterExecutor(JobCenterSettings settings) {
        return new JobCenterExecutor(settings);
    }

    @Bean
    public JobScanner jobCenterScanner(ConfigurableListableBeanFactory beanFactory, JobCenterExecutor executor) {
        return new JobScanner(beanFactory, executor);
    }

    @Bean
    public JobCenterLifecycle jobCenterLifecycle(JobCenterExecutor executor, JobCenterSettings settings) {
        return new JobCenterLifecycle(executor, settings);
    }
}
