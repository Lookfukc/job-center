package io.github.lookfukc.jobcenter;

import org.springframework.beans.factory.config.ConfigurableListableBeanFactory;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Condition;
import org.springframework.context.annotation.Conditional;
import org.springframework.context.annotation.Configuration;
import org.springframework.core.env.Environment;

/**
 * 自动配置。注册在 META-INF/spring.factories 和 META-INF/spring/org.springframework.boot.autoconfigure.AutoConfiguration.imports
 * 两处，所以 Spring Boot 2.x、3.x、4.x 都能装上。
 *
 * <p>这里只用 Spring Framework 的注解，一个 {@code org.springframework.boot.*} 的类都不碰：Boot 2 到 3 把 javax 换成了 jakarta，
 * 一堆类也搬了家，碰了就不能一个 jar 通吃。配置从 {@link Environment} 里读，所以 {@code JOB_CENTER_SERVER} 这类环境变量也对得上。
 *
 * <p>装配了四样东西：
 * <ol>
 * <li>{@link JobCenterSettings}：配置，配了中心地址就校验，错了应用起不来；</li>
 * <li>{@link JobCenterExecutor}：执行器；</li>
 * <li>{@link JobScanner}：所有单例建好之后扫一遍 bean，把 {@link JobCenterJob} 方法和 {@link JobDefinition} bean 登记进去；</li>
 * <li>{@link JobCenterLifecycle}：最后启动、最先停止的那个——启动执行器、报心跳，关闭时等任务收尾。</li>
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
