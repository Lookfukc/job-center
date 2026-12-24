package io.github.lookfukc.jobcenter;

import org.springframework.context.annotation.Condition;
import org.springframework.context.annotation.ConditionContext;
import org.springframework.core.type.AnnotatedTypeMetadata;

/** {@code job-center.enabled} 是 false、off、no、0 时整个自动配置都不装。别的值（包括没配）都算开。 */
final class JobCenterEnabledCondition implements Condition {
    @Override
    public boolean matches(ConditionContext context, AnnotatedTypeMetadata metadata) {
        String value = context.getEnvironment().getProperty(JobCenterSettings.PREFIX + ".enabled");
        return !JobCenterSettings.isDisabled(value);
    }
}
