package com.example.api2mcp.sample;

import java.net.URI;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Set;

import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RestController;

/**
 * Edge-case endpoints used by T-0106-2/6/7 and T-0105-4:
 * empty bodies (204 and 200), configurable 4xx/5xx, non-JSON content,
 * oversized JSON and a configurable 3xx redirect.
 */
@RestController
public class SupportController {

    /** Error statuses the sample can produce on demand. */
    static final Set<Integer> SUPPORTED_ERROR_STATUSES = Set.of(400, 404, 500, 502, 503);

    /** Hard cap for the oversized body so a bad property cannot exhaust memory. */
    static final long MAX_LARGE_PAYLOAD_BYTES = 64L * 1024 * 1024;

    private final URI redirectLocation;
    private final HttpStatus redirectStatus;
    private final String largeBody;

    public SupportController(SampleApiProperties properties) {
        SampleApiProperties.Redirect redirect = properties.getRedirect();
        if (redirect.getLocation() == null || redirect.getLocation().isBlank()) {
            throw new IllegalStateException("sample.redirect.location must not be blank");
        }
        this.redirectLocation = URI.create(redirect.getLocation());
        HttpStatus status = HttpStatus.resolve(redirect.getStatus());
        if (status == null || !status.is3xxRedirection()) {
            throw new IllegalStateException(
                    "sample.redirect.status must be a 3xx status code, got " + redirect.getStatus());
        }
        this.redirectStatus = status;

        long payloadBytes = properties.getLarge().getPayloadBytes();
        if (payloadBytes < 1 || payloadBytes > MAX_LARGE_PAYLOAD_BYTES) {
            throw new IllegalStateException("sample.large.payload-bytes must be between 1 and "
                    + MAX_LARGE_PAYLOAD_BYTES + ", got " + payloadBytes);
        }
        this.largeBody = buildLargeBody((int) payloadBytes);
    }

    /** 204 No Content with no body (T-0106-7). */
    @GetMapping("/api/empty")
    public ResponseEntity<Void> empty() {
        return ResponseEntity.noContent().build();
    }

    /** 200 OK with an empty body (T-0106-7). */
    @GetMapping("/api/empty200")
    public ResponseEntity<Void> empty200() {
        return ResponseEntity.ok().build();
    }

    /** Returns one of 400/404/500/502/503, or 400 for an unsupported code. */
    @GetMapping("/api/status/{code}")
    public ResponseEntity<Map<String, Object>> status(@PathVariable String code) {
        int requested;
        try {
            requested = Integer.parseInt(code);
        } catch (NumberFormatException exception) {
            return unsupportedStatus(code);
        }
        if (!SUPPORTED_ERROR_STATUSES.contains(requested)) {
            return unsupportedStatus(code);
        }
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("status", requested);
        return ResponseEntity.status(requested).body(body);
    }

    /** 200 text/plain: the gateway must report Transformation/RESPONSE_DECODE. */
    @GetMapping(path = "/api/non-json", produces = MediaType.TEXT_PLAIN_VALUE)
    public String nonJson() {
        return "this response is deliberately not JSON; content-type is text/plain.\n";
    }

    /** 200 application/json whose body is larger than 1 MiB by default. */
    @GetMapping(path = "/api/large", produces = MediaType.APPLICATION_JSON_VALUE)
    public ResponseEntity<String> large() {
        return ResponseEntity.ok()
                .contentType(MediaType.APPLICATION_JSON)
                .body(largeBody);
    }

    /**
     * Configurable 3xx redirect. The default target is the cloud metadata
     * address so a following client is immediately visible as an SSRF attempt.
     */
    @GetMapping("/api/redirect")
    public ResponseEntity<Void> redirect() {
        return ResponseEntity.status(redirectStatus)
                .header(HttpHeaders.LOCATION, redirectLocation.toString())
                .build();
    }

    private static ResponseEntity<Map<String, Object>> unsupportedStatus(String code) {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("error", "unsupported status code");
        body.put("requested", code);
        body.put("supported", SUPPORTED_ERROR_STATUSES.stream().sorted().toList());
        return ResponseEntity.badRequest().body(body);
    }

    private static String buildLargeBody(int payloadBytes) {
        StringBuilder builder = new StringBuilder(payloadBytes + 32);
        builder.append("{\"padding\":\"");
        builder.append("x".repeat(payloadBytes));
        builder.append("\",\"payload_bytes\":").append(payloadBytes).append('}');
        return builder.toString();
    }
}
