package io.github.lookfukc.jobcenter;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.atomic.AtomicBoolean;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;
import org.springframework.aop.framework.Advised;
import org.springframework.beans.factory.SmartInitializingSingleton;
import org.springframework.beans.factory.config.BeanDefinition;
import org.springframework.beans.factory.config.ConfigurableListableBeanFactory;
import org.springframework.core.MethodIntrospector;
import org.springframework.core.annotation.AnnotatedElementUtils;
import org.springframework.util.ClassUtils;
import org.springframework.util.ReflectionUtils;

/**
 * 所有单例创建完成后执行一次扫描：带 {@link JobCenterJob} 的方法、类型为 {@link JobDefinition} 的 bean，都注册到执行器。
 * 扫描在执行器启动之前执行，因此首次心跳即携带完整的任务清单。
 *
 * <p>bean 被代理时同样能找到：JDK 动态代理沿 {@link Advised} 找到目标对象，CGLIB 代理取其父类。调用时仍经过代理对象，
 * 因此事务、缓存等通知仍然生效。
 *
 * <p>懒加载（{@code @Lazy}）的 bean 不会被扫描提前创建：扫描只查看它声明的类，任务实际执行时才从容器获取。
 * 限制在于：懒加载 bean 声明的类型如果是接口，只能识别接口上标注注解的方法——注解写在实现类的方法上时，
 * 须将注解移到接口方法上，或改为注册一个 {@link JobDefinition} bean。
 */
final class JobScanner implements SmartInitializingSingleton {
    private final Log log = LogFactory.getLog(JobScanner.class);
    private final ConfigurableListableBeanFactory beanFactory;
    private final JobCenterExecutor executor;

    JobScanner(ConfigurableListableBeanFactory beanFactory, JobCenterExecutor executor) {
        this.beanFactory = beanFactory;
        this.executor = executor;
    }

    @Override
    public void afterSingletonsInstantiated() {
        List<RegisteredJob> found = new ArrayList<>();
        // JobDefinition bean 只有获取实例后才能知道其内容，因此这类 bean 会被创建
        Set<String> definitionBeans = new HashSet<>(
                Arrays.asList(beanFactory.getBeanNamesForType(JobDefinition.class)));
        for (String name : beanFactory.getBeanDefinitionNames()) {
            if (definitionBeans.contains(name)) {
                continue;
            }
            BeanDefinition definition = beanFactory.getBeanDefinition(name);
            // 跳过抽象父定义、非单例和框架内部 bean
            if (definition.isAbstract() || !definition.isSingleton()
                    || definition.getRole() == BeanDefinition.ROLE_INFRASTRUCTURE) {
                continue;
            }
            Class<?> type = typeOf(name);
            if (type != null && isOwnType(type)) {
                continue;
            }
            try {
                if (beanFactory.containsSingleton(name)) {
                    // 已创建的 bean：检查现有实例，代理同样可解包
                    collectInstance(name, beanFactory.getBean(name), found);
                } else if (type != null) {
                    // 懒加载的：只检查声明的类，不创建实例
                    collectClass(name, type, found);
                }
            } catch (RuntimeException e) {
                throw new IllegalStateException("扫描 bean " + name + " 的任务失败: " + e.getMessage(), e);
            }
        }
        for (String name : definitionBeans) {
            found.add(RegisteredJob.fromDefinition(beanFactory.getBean(name, JobDefinition.class),
                    "JobDefinition bean \"" + name + "\""));
        }
        int annotations = 0;
        int definitions = 0;
        for (RegisteredJob job : found) {
            executor.register(job);
            if (job.source.startsWith("注解方法")) {
                annotations++;
            } else {
                definitions++;
            }
        }
        log.info("job-center 已注册 " + found.size() + " 个任务（注解方法 " + annotations + "，JobDefinition bean "
                + definitions + "）");
    }

    /** bean 声明的类型。无法确定时（例如需要等 FactoryBean 创建后才能确定）返回 null。 */
    private Class<?> typeOf(String name) {
        try {
            return beanFactory.getType(name);
        } catch (RuntimeException e) {
            return null;
        }
    }

    private static boolean isOwnType(Class<?> type) {
        return type == JobCenterExecutor.class || type == JobScanner.class || type == JobCenterLifecycle.class
                || type == JobCenterSettings.class;
    }

    private static boolean isOwnInstance(Object bean) {
        return bean instanceof JobCenterExecutor || bean instanceof JobScanner || bean instanceof JobCenterLifecycle
                || bean instanceof JobCenterSettings;
    }

    private static Map<Method, JobCenterJob> annotatedMethods(Class<?> type) {
        return MethodIntrospector.selectMethods(type,
                (MethodIntrospector.MetadataLookup<JobCenterJob>) method -> AnnotatedElementUtils
                        .findMergedAnnotation(method, JobCenterJob.class));
    }

    private static String source(String beanName, Class<?> targetClass, Method method) {
        return "注解方法 " + targetClass.getName() + "." + method.getName() + "()（bean " + beanName + "）";
    }

    /** 已创建的 bean：解开代理找到目标类，调用时尽量经过代理对象。 */
    private void collectInstance(String beanName, Object bean, List<RegisteredJob> out) {
        if (isOwnInstance(bean)) {
            return;
        }
        Object target = bean;
        for (int depth = 0; depth < 8 && target instanceof Advised; depth++) {
            try {
                Object t = ((Advised) target).getTargetSource().getTarget();
                if (t == null || t == target) {
                    break;
                }
                target = t;
            } catch (Exception e) {
                break;
            }
        }
        Class<?> targetClass = ClassUtils.getUserClass(target.getClass());
        for (Map.Entry<Method, JobCenterJob> e : annotatedMethods(targetClass).entrySet()) {
            Method method = e.getKey();
            String source = source(beanName, targetClass, method);
            checkSignature(method, e.getValue().name(), source);
            Object invokeTarget = bean;
            Method invokeMethod = method;
            if (!targetClass.isInstance(bean)) {
                // JDK 动态代理：在代理实现的接口上查找同一个方法，使通知生效
                Method onInterface = findInterfaceMethod(bean.getClass(), method);
                if (onInterface != null) {
                    invokeMethod = onInterface;
                } else {
                    warnBypass(source);
                    invokeTarget = target;
                }
            }
            ReflectionUtils.makeAccessible(invokeMethod);
            final Object target0 = invokeTarget;
            final Method method0 = invokeMethod;
            out.add(RegisteredJob.fromAnnotation(e.getValue(), ctx -> invoke(target0, method0, ctx), source));
        }
    }

    /** 尚未创建的 bean：只检查声明的类。任务实际执行时才从容器获取，此时它可能已经是代理。 */
    private void collectClass(String beanName, Class<?> type, List<RegisteredJob> out) {
        Class<?> targetClass = ClassUtils.getUserClass(type);
        for (Map.Entry<Method, JobCenterJob> e : annotatedMethods(targetClass).entrySet()) {
            Method method = e.getKey();
            String source = source(beanName, targetClass, method);
            checkSignature(method, e.getValue().name(), source);
            ReflectionUtils.makeAccessible(method);
            out.add(RegisteredJob.fromAnnotation(e.getValue(), new LazyInvocation(beanName, method, source), source));
        }
    }

    private void warnBypass(String source) {
        log.warn("任务 " + source + " 不在 bean 实现的接口上，只能绕过代理直接调用目标对象（事务等通知不生效）");
    }

    private static Object invoke(Object target, Method method, JobContext ctx) throws Throwable {
        try {
            return method.getParameterTypes().length == 0 ? method.invoke(target) : method.invoke(target, ctx);
        } catch (InvocationTargetException ite) {
            throw ite.getCause();
        }
    }

    private static Method findInterfaceMethod(Class<?> proxyClass, Method method) {
        for (Class<?> iface : proxyClass.getInterfaces()) {
            try {
                return iface.getMethod(method.getName(), method.getParameterTypes());
            } catch (NoSuchMethodException ignored) {
                // 继续检查下一个接口
            }
        }
        return null;
    }

    private static void checkSignature(Method method, String name, String source) {
        int mods = method.getModifiers();
        if (!Modifier.isPublic(mods) || Modifier.isAbstract(mods) || Modifier.isStatic(mods)) {
            throw new IllegalArgumentException("任务 " + name + "（" + source + "）必须是公共的实例方法");
        }
        Class<?> ret = method.getReturnType();
        if (ret != void.class && ret != String.class) {
            throw new IllegalArgumentException(
                    "任务 " + name + "（" + source + "）的返回值仅支持 void 或 String，当前为 " + ret.getName());
        }
        Class<?>[] params = method.getParameterTypes();
        if (params.length > 1 || (params.length == 1 && params[0] != JobContext.class)) {
            throw new IllegalArgumentException("任务 " + name + "（" + source + "）的参数仅支持空或一个 JobContext");
        }
    }

    /** 任务执行时才从容器获取 bean。获取到的是 JDK 代理且方法不在其接口上时，只能调用目标对象。 */
    private final class LazyInvocation implements RegisteredJob.Invocation {
        private final String beanName;
        private final Method method;
        private final String source;
        private final AtomicBoolean warned = new AtomicBoolean();

        LazyInvocation(String beanName, Method method, String source) {
            this.beanName = beanName;
            this.method = method;
            this.source = source;
        }

        @Override
        public Object invoke(JobContext ctx) throws Throwable {
            Object bean = beanFactory.getBean(beanName);
            Object target = bean;
            Method m = method;
            if (!method.getDeclaringClass().isInstance(bean) && bean instanceof Advised) {
                Method onInterface = findInterfaceMethod(bean.getClass(), method);
                if (onInterface != null) {
                    m = onInterface;
                } else {
                    target = ((Advised) bean).getTargetSource().getTarget();
                    if (target == null || !method.getDeclaringClass().isInstance(target)) {
                        throw new IllegalStateException("任务 " + source + " 无法调用：bean 是代理，接口上没有该方法，也无法获取目标对象");
                    }
                    if (warned.compareAndSet(false, true)) {
                        warnBypass(source);
                    }
                }
            }
            return JobScanner.invoke(target, m, ctx);
        }
    }
}
