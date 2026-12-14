package com.example.api2mcp.sample;

import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ConcurrentMap;
import java.util.concurrent.atomic.AtomicLong;

import org.springframework.stereotype.Service;

/**
 * In-memory request counters.
 *
 * <p>Every business request is counted by method and by {@code METHOD path}.
 * The counter management endpoints themselves are excluded by
 * {@link RequestCountingInterceptor}, so reading the counters never changes
 * them. When {@code sample.counters.enabled=false} the endpoints stay callable
 * but report {@code enabled=false} and no request is recorded.
 */
@Service
public class CounterService {

    private final boolean enabled;
    private final AtomicLong total = new AtomicLong();
    private final ConcurrentMap<String, AtomicLong> byMethod = new ConcurrentHashMap<>();
    private final ConcurrentMap<String, AtomicLong> byEndpoint = new ConcurrentHashMap<>();

    public CounterService(SampleApiProperties properties) {
        this.enabled = properties.getCounters().isEnabled();
    }

    public boolean isEnabled() {
        return enabled;
    }

    public void record(String method, String path) {
        if (!enabled || method == null || path == null || path.isEmpty()) {
            return;
        }
        total.incrementAndGet();
        byMethod.computeIfAbsent(method, key -> new AtomicLong()).incrementAndGet();
        byEndpoint.computeIfAbsent(method + " " + path, key -> new AtomicLong()).incrementAndGet();
    }

    /** Returns a deterministic snapshot (sorted keys) for JSON serialization. */
    public Map<String, Object> snapshot() {
        Map<String, Object> result = new TreeMap<>();
        if (!enabled) {
            result.put("by_endpoint", Map.of());
            result.put("by_method", Map.of());
            result.put("enabled", false);
            result.put("message", "counter collection is disabled (sample.counters.enabled=false)");
            result.put("total", 0L);
            return result;
        }
        result.put("by_endpoint", snapshot(byEndpoint));
        result.put("by_method", snapshot(byMethod));
        result.put("enabled", true);
        result.put("total", total.get());
        return result;
    }

    public void reset() {
        if (!enabled) {
            return;
        }
        total.set(0);
        byMethod.clear();
        byEndpoint.clear();
    }

    private static Map<String, Long> snapshot(ConcurrentMap<String, AtomicLong> source) {
        Map<String, Long> sorted = new TreeMap<>();
        source.forEach((key, value) -> sorted.put(key, value.get()));
        return sorted;
    }
}
