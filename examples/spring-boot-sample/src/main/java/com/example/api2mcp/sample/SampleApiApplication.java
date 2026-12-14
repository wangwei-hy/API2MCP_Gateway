package com.example.api2mcp.sample;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.boot.context.properties.ConfigurationPropertiesScan;

/**
 * Local sample REST API used as the upstream of the API2MCP Gateway.
 *
 * <p>The application is intentionally small and dependency-free beyond Spring
 * Boot Web: it exists to exercise GET/POST mapping, 204/200 empty bodies,
 * configurable 4xx/5xx statuses, non-JSON bodies, oversized bodies and
 * non-followed 3xx redirects (see {@code docs/testing/test-cases-v0.1.md}
 * T-0106-1/2/6/7 and T-0105-4).
 */
@SpringBootApplication
@ConfigurationPropertiesScan
public class SampleApiApplication {

    public static void main(String[] args) {
        SpringApplication.run(SampleApiApplication.class, args);
    }
}
