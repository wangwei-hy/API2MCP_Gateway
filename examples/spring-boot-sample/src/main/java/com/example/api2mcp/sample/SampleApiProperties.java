package com.example.api2mcp.sample;

import org.springframework.boot.context.properties.ConfigurationProperties;

/**
 * Configuration for the sample API. Every value has a deterministic default so
 * the application starts with no external configuration.
 *
 * <p>Bindings (application.properties or command line / environment):
 *
 * <ul>
 *   <li>{@code sample.counters.enabled} (default {@code true})</li>
 *   <li>{@code sample.redirect.location} (default {@code http://169.254.169.254/latest/meta-data/})</li>
 *   <li>{@code sample.redirect.status} (default {@code 302})</li>
 *   <li>{@code sample.large.payload-bytes} (default {@code 1200000})</li>
 * </ul>
 */
@ConfigurationProperties(prefix = "sample")
public class SampleApiProperties {

    private final Counters counters = new Counters();
    private final Redirect redirect = new Redirect();
    private final Large large = new Large();

    public Counters getCounters() {
        return counters;
    }

    public Redirect getRedirect() {
        return redirect;
    }

    public Large getLarge() {
        return large;
    }

    /** Request counting switch used by the T-0106-4 "POST count = 1" assertions. */
    public static class Counters {

        private boolean enabled = true;

        public boolean isEnabled() {
            return enabled;
        }

        public void setEnabled(boolean enabled) {
            this.enabled = enabled;
        }
    }

    /** Redirect target used by T-0106-6 (dangerous 3xx must not be followed). */
    public static class Redirect {

        private String location = "http://169.254.169.254/latest/meta-data/";
        private int status = 302;

        public String getLocation() {
            return location;
        }

        public void setLocation(String location) {
            this.location = location;
        }

        public int getStatus() {
            return status;
        }

        public void setStatus(int status) {
            this.status = status;
        }
    }

    /**
     * Oversized JSON body length. The default is above 1 MiB; raise it above
     * {@code upstream_max_response_bytes} to exercise RESPONSE_TOO_LARGE.
     */
    public static class Large {

        private long payloadBytes = 1_200_000L;

        public long getPayloadBytes() {
            return payloadBytes;
        }

        public void setPayloadBytes(long payloadBytes) {
            this.payloadBytes = payloadBytes;
        }
    }
}
