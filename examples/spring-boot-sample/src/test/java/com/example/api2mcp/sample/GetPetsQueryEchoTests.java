package com.example.api2mcp.sample;

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;

/**
 * Covers the {@code listPets} operation ({@code GET /pets}) of
 * {@code testdata/openapi/petstore.json}: the upstream must echo the mapped
 * {@code limit} query parameter and return a non-empty pet list (CR-0006).
 */
@SpringBootTest
@AutoConfigureMockMvc
class GetPetsQueryEchoTests {

    @Autowired
    private MockMvc mockMvc;

    @Test
    void listPetsEchoesLimitQueryAndReturnsPets() throws Exception {
        mockMvc.perform(get("/pets").queryParam("limit", "5"))
                .andExpect(status().isOk())
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_JSON))
                .andExpect(jsonPath("$.method").value("GET"))
                .andExpect(jsonPath("$.path").value("/pets"))
                .andExpect(jsonPath("$.query.limit").value("5"))
                .andExpect(jsonPath("$.pets").isNotEmpty());
    }
}
