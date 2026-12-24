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
 * 所有单例都建好之后扫一遍：带 {@link JobCenterJob} 的方法、类型是 {@link JobDefinition} 的 bean，都登记到执行器里。
 * 这一步在执行器启动之前，所以第一次心跳就带着完整的任务清单。
 *
 * <p>bean 被代理了也能找到：JDK 动态代理沿着 {@link Advised} 找到目标对象，CGLIB 代理取它的父类。调用时还是走代理对象，
 * 所以事务、缓存这类通知照样生效。
 *
 * <p>懒加载（{@code @Lazy}）的 bean 不会被这里提前创建：先看它声明的类，真要跑任务时才从容器里取。
 * 代价是懒加载 bean 声明的类型如果是接口，只能看到接口上写了注解的方法——注解写在实现类的方法上时，
 * 要么把注解挪到接口方法上，要么登记一个 {@link JobDefinition} bean。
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
        // JobDefinition bean 只有拿到手才知道里面写了什么，所以这类是会创建的
        Set<String> definitionBeans = new HashSet<>(
                Arrays.asList(beanFactory.getBeanNamesForType(JobDefinition.class)));
        for (String name : beanFactory.getBeanDefinitionNames()) {
            if (definitionBeans.contains(name)) {
                continue;
            }
            BeanDefinition definition = beanFactory.getBeanDefinition(name);
            // 抽象的父定义、非单例、框架自己的内部 bean 都不看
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
                    // 已经建好的：拿现成的实例看，代理也能解开
                    collectInstance(name, beanFactory.getBean(name), found);
                } else if (type != null) {
                    // 懒加载的：只看声明的类，不创建
                    collectClass(name, type, found);
                }
            } catch (RuntimeException e) {
                throw new IllegalStateException("扫 bean " + name + " 上的任务失败: " + e.getMessage(), e);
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
        log.info("job-center 登记了 " + found.size() + " 个任务（注解方法 " + annotations + "，JobDefinition bean "
                + definitions + "）");
    }

    /** bean 声明的类型。看不出来（比如要等 FactoryBean 造出来才知道）就是 null。 */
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

    /** 已经建好的 bean：解开代理找目标类，调用时尽量走代理对象。 */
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
                // JDK 动态代理：找代理实现的接口上的同一个方法，这样通知才会生效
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

    /** 还没创建的 bean：只看声明的类。任务真要跑的时候再从容器里取，那时候它可能已经是代理了。 */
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
        log.warn("任务 " + source + " 不在 bean 实现的接口上，只能绕过代理直接调目标对象（事务这类通知不生效）");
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
                // 换下一个接口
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
                    "任务 " + name + "（" + source + "）的返回值只能是 void 或 String，现在是 " + ret.getName());
        }
        Class<?>[] params = method.getParameterTypes();
        if (params.length > 1 || (params.length == 1 && params[0] != JobContext.class)) {
            throw new IllegalArgumentException("任务 " + name + "（" + source + "）的参数只能是空或者一个 JobContext");
        }
    }

    /** 跑的时候才从容器里取 bean。取出来是 JDK 代理、而方法不在它的接口上时，只能拿目标对象来调。 */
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
                        throw new IllegalStateException("任务 " + source + " 调不了：bean 是代理，接口上没有这个方法，也拿不到目标对象");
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
