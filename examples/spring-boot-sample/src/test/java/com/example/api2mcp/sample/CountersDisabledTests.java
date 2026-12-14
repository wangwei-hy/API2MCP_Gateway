package com.example.api2mcp.sample;

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.test.web.servlet.MockMvc;

/** sample.counters.enabled=false: endpoints stay callable and report disabled. */
@SpringBootTest(properties = "sample.counters.enabled=false")
@AutoConfigureMockMvc
class CountersDisabledTests {

    @Autowired
    private MockMvc mockMvc;

    @Test
    void counterEndpointsStayAvailableAndReportDisabled() throws Exception {
        mockMvc.perform(get("/api/pets/3")).andExpect(status().isOk());

        mockMvc.perform(get("/api/counters"))
                .andExpect(status().isOk())
                .andExpect(jsonPath("$.enabled").value(false))
                .andExpect(jsonPath("$.total").value(0))
                .andExpect(jsonPath("$.by_method").isEmpty())
                .andExpect(jsonPath("$.message").exists());

        mockMvc.perform(post("/api/counters/reset"))
                .andExpect(status().isOk())
                .andExpect(jsonPath("$.enabled").value(false))
                .andExpect(jsonPath("$.reset").value(false));
    }
}
