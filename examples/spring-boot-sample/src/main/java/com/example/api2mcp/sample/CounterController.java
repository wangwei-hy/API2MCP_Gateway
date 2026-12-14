package com.example.api2mcp.sample;

import java.util.LinkedHashMap;
import java.util.Map;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

/**
 * Request counters used by T-0106-4: {@code GET /api/counters} reads the
 * counters and {@code POST /api/counters/reset} clears them. Both endpoints are
 * excluded from counting and stay available when
 * {@code sample.counters.enabled=false}, in which case they report
 * {@code enabled=false}.
 */
@RestController
@RequestMapping("/api/counters")
public class CounterController {

    private final CounterService counters;

    public CounterController(CounterService counters) {
        this.counters = counters;
    }

    @GetMapping
    public Map<String, Object> read() {
        return counters.snapshot();
    }

    @PostMapping("/reset")
    public Map<String, Object> reset() {
        Map<String, Object> body = new LinkedHashMap<>();
        if (!counters.isEnabled()) {
            body.put("enabled", false);
            body.put("reset", false);
            body.put("message", "counter collection is disabled (sample.counters.enabled=false)");
            return body;
        }
        counters.reset();
        body.put("enabled", true);
        body.put("reset", true);
        body.put("total", 0L);
        return body;
    }
}
