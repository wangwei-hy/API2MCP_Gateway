package com.example.api2mcp.sample;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;

import org.springframework.web.servlet.HandlerInterceptor;

/**
 * Records every mapped business request exactly once, before the controller
 * runs. Counter management endpoints ({@code /api/counters...}) are skipped so
 * polling the counters is side-effect free.
 */
public class RequestCountingInterceptor implements HandlerInterceptor {

    static final String COUNTERS_PREFIX = "/api/counters";

    private final CounterService counters;

    public RequestCountingInterceptor(CounterService counters) {
        this.counters = counters;
    }

    @Override
    public boolean preHandle(HttpServletRequest request, HttpServletResponse response, Object handler) {
        String path = request.getRequestURI();
        if (path != null && path.startsWith(COUNTERS_PREFIX)) {
            return true;
        }
        counters.record(request.getMethod(), path);
        return true;
    }
}
