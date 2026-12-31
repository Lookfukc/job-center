package io.github.lookfukc.jobcenter;

import org.springframework.context.annotation.Condition;
import org.springframework.context.annotation.ConditionContext;
import org.springframework.core.type.AnnotatedTypeMetadata;

/** {@code job-center.enabled} 为 false、off、no、0 时不装配自动配置的任何 bean；其他值（包括未配置）视为启用。 */
final class JobCenterEnabledCondition implements Condition {
    @Override
    public boolean matches(ConditionContext context, AnnotatedTypeMetadata metadata) {
        String value = context.getEnvironment().getProperty(JobCenterSettings.PREFIX + ".enabled");
        return !JobCenterSettings.isDisabled(value);
    }
}
