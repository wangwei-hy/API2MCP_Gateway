package com.example.api2mcp.sample;

import org.springframework.context.annotation.Configuration;
import org.springframework.web.servlet.config.annotation.InterceptorRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;

/** Registers the request-counting interceptor for all MVC handlers. */
@Configuration
public class WebConfig implements WebMvcConfigurer {

    private final CounterService counters;

    public WebConfig(CounterService counters) {
        this.counters = counters;
    }

    @Override
    public void addInterceptors(InterceptorRegistry registry) {
        registry.addInterceptor(new RequestCountingInterceptor(counters)).addPathPatterns("/**");
    }
}
