package com.example.api2mcp.sample;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;

/**
 * Covers the response classes the gateway needs from its upstream: 200 JSON,
 * 204/200 empty, 4xx/5xx, non-JSON, oversized bodies, 3xx redirects and
 * request counting.
 */
@SpringBootTest
@AutoConfigureMockMvc
class SampleApiApplicationTests {

    @Autowired
    private MockMvc mockMvc;

    @Test
    void getPetReturnsJsonWithIdNameAndStatus() throws Exception {
        mockMvc.perform(get("/api/pets/42"))
                .andExpect(status().isOk())
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_JSON))
                .andExpect(jsonPath("$.id").value("42"))
                .andExpect(jsonPath("$.name").value("pet-42"))
                .andExpect(jsonPath("$.status").value("available"));
    }

    @Test
    void petstorePathAliasReturnsTheSamePayload() throws Exception {
        mockMvc.perform(get("/pets/7"))
                .andExpect(status().isOk())
                .andExpect(jsonPath("$.id").value("7"))
                .andExpect(jsonPath("$.name").value("pet-7"));
    }

    @Test
    void postPetEchoesBodyQueryAndHeaders() throws Exception {
        mockMvc.perform(post("/api/pets")
                        .queryParam("verbose", "true")
                        .header("X-Trace-Tag", "trace-1")
                        .contentType(MediaType.APPLICATION_JSON)
                        .content("{\"id\":\"9\",\"name\":\"Rex\"}"))
                .andExpect(status().isOk())
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_JSON))
                .andExpect(jsonPath("$.method").value("POST"))
                .andExpect(jsonPath("$.path").value("/api/pets"))
                .andExpect(jsonPath("$.query.verbose").value("true"))
                .andExpect(jsonPath("$.headers['x-trace-tag']").value("trace-1"))
                .andExpect(jsonPath("$.body.id").value("9"))
                .andExpect(jsonPath("$.body.name").value("Rex"));
    }

    @Test
    void emptyEndpointsReturn204And200WithoutBody() throws Exception {
        mockMvc.perform(get("/api/empty"))
                .andExpect(status().isNoContent())
                .andExpect(content().bytes(new byte[0]));

        mockMvc.perform(get("/api/empty200"))
                .andExpect(status().isOk())
                .andExpect(content().bytes(new byte[0]));
    }

    @Test
    void statusEndpointReturnsRequestedErrorCodes() throws Exception {
        for (int code : new int[] {400, 404, 500, 502, 503}) {
            mockMvc.perform(get("/api/status/" + code))
                    .andExpect(status().is(code))
                    .andExpect(jsonPath("$.status").value(code));
        }

        mockMvc.perform(get("/api/status/418"))
                .andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.error").value("unsupported status code"));
    }

    @Test
    void redirectReturns302WithMetadataLocation() throws Exception {
        mockMvc.perform(get("/api/redirect"))
                .andExpect(status().isFound())
                .andExpect(header().string("Location", "http://169.254.169.254/latest/meta-data/"));
    }

    @Test
    void nonJsonEndpointReturnsPlainText() throws Exception {
        mockMvc.perform(get("/api/non-json"))
                .andExpect(status().isOk())
                .andExpect(content().contentTypeCompatibleWith(MediaType.TEXT_PLAIN))
                .andExpect(content().string(org.hamcrest.Matchers.containsString("not JSON")));
    }

    @Test
    void largeResponseExceedsOneMiB() throws Exception {
        byte[] body = mockMvc.perform(get("/api/large"))
                .andExpect(status().isOk())
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_JSON))
                .andReturn()
                .getResponse()
                .getContentAsByteArray();

        assertThat(body.length).isGreaterThan(1024 * 1024);
    }

    @Test
    void countersTrackBusinessRequestsAndReset() throws Exception {
        mockMvc.perform(post("/api/counters/reset")).andExpect(status().isOk());

        mockMvc.perform(get("/api/pets/1")).andExpect(status().isOk());
        mockMvc.perform(get("/api/pets/1")).andExpect(status().isOk());
        mockMvc.perform(post("/api/pets")
                        .contentType(MediaType.APPLICATION_JSON)
                        .content("{\"id\":\"2\",\"name\":\"B\"}"))
                .andExpect(status().isOk());

        mockMvc.perform(get("/api/counters"))
                .andExpect(status().isOk())
                .andExpect(jsonPath("$.enabled").value(true))
                .andExpect(jsonPath("$.total").value(3))
                .andExpect(jsonPath("$.by_method.GET").value(2))
                .andExpect(jsonPath("$.by_method.POST").value(1))
                .andExpect(jsonPath("$.by_endpoint['GET /api/pets/1']").value(2));
    }
}
