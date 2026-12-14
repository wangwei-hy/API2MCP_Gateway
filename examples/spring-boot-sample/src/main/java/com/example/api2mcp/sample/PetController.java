package com.example.api2mcp.sample;

import com.fasterxml.jackson.databind.JsonNode;
import jakarta.servlet.http.HttpServletRequest;

import java.util.Collections;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.TreeMap;

import org.springframework.util.MultiValueMap;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

/**
 * Pet endpoints used by T-0106-1 (GET/POST path, query, header and JSON body
 * mapping).
 *
 * <p>{@code /pets} and {@code /pets/{id}} are aliases of the {@code /api/...}
 * routes so the bundled {@code testdata/openapi/petstore.json} spec works
 * unchanged with {@code upstream_base_url=http://127.0.0.1:9090}.
 */
@RestController
public class PetController {

    @GetMapping({"/api/pets/{id}", "/pets/{id}"})
    public Map<String, Object> getPet(@PathVariable String id) {
        Map<String, Object> pet = new LinkedHashMap<>();
        pet.put("id", id);
        pet.put("name", "pet-" + id);
        pet.put("status", "available");
        return pet;
    }

    /**
     * Lists pets and echoes every query parameter under {@code query} (sorted
     * keys, single value as string, multiple values as list), so callers can
     * assert the gateway's query mapping. Serves the {@code listPets}
     * operation of {@code testdata/openapi/petstore.json}.
     */
    @GetMapping({"/api/pets", "/pets"})
    public Map<String, Object> listPets(
            @RequestParam MultiValueMap<String, String> query,
            HttpServletRequest request) {

        Map<String, Object> queryEcho = new TreeMap<>();
        query.forEach((name, values) -> queryEcho.put(name, singleOrList(values)));

        Map<String, Object> echo = new LinkedHashMap<>();
        echo.put("method", request.getMethod());
        echo.put("path", request.getRequestURI());
        echo.put("query", queryEcho);
        echo.put("pets", List.of(pet("1"), pet("2")));
        return echo;
    }

    /**
     * Echoes the received JSON body plus every query parameter and request
     * header, so callers can assert exactly what the gateway forwarded.
     * Header names are echoed in lower case; HTTP header names are
     * case-insensitive.
     */
    @PostMapping({"/api/pets", "/pets"})
    public Map<String, Object> createPet(
            @RequestBody(required = false) JsonNode body,
            @RequestParam MultiValueMap<String, String> query,
            HttpServletRequest request) {

        Map<String, Object> queryEcho = new TreeMap<>();
        query.forEach((name, values) -> queryEcho.put(name, singleOrList(values)));

        Map<String, Object> headerEcho = new TreeMap<>();
        Enumeration<String> headerNames = request.getHeaderNames();
        if (headerNames != null) {
            for (String name : Collections.list(headerNames)) {
                headerEcho.put(name.toLowerCase(Locale.ROOT), singleOrList(Collections.list(request.getHeaders(name))));
            }
        }

        Map<String, Object> echo = new LinkedHashMap<>();
        echo.put("method", request.getMethod());
        echo.put("path", request.getRequestURI());
        echo.put("query", queryEcho);
        echo.put("headers", headerEcho);
        echo.put("body", body);
        return echo;
    }

    private static Map<String, Object> pet(String id) {
        Map<String, Object> pet = new LinkedHashMap<>();
        pet.put("id", id);
        pet.put("name", "pet-" + id);
        pet.put("status", "available");
        return pet;
    }

    private static Object singleOrList(List<String> values) {
        if (values.size() == 1) {
            return values.get(0);
        }
        return List.copyOf(values);
    }
}
