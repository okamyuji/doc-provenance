package dev.docprovenance.pdf;

import com.fasterxml.jackson.core.JsonFactory;
import com.fasterxml.jackson.core.StreamReadFeature;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import eu.europa.esig.dss.spi.client.http.DataLoader;
import eu.europa.esig.dss.spi.exception.DSSExternalResourceException;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.List;

final class Protocol {
    static final ObjectMapper JSON = new ObjectMapper(
            JsonFactory.builder().enable(StreamReadFeature.STRICT_DUPLICATE_DETECTION).build())
            .enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS);
    private static final int MAX_LINE = 12 * 1024 * 1024;
    private static final int MAX_FETCH_BODY = 8 * 1024 * 1024;
    private final InputStream input;
    private final OutputStream output;
    private IOException failure;

    Protocol(InputStream input, OutputStream output) {
        this.input = new BufferedInputStream(input);
        this.output = output;
    }

    JsonNode read(String expectedType) throws IOException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        int value = input.read();
        while (value != '\n' && value != -1 && bytes.size() < MAX_LINE) {
            bytes.write(value);
            value = input.read();
        }
        if (value != '\n' || bytes.size() == 0) {
            throw new IOException("truncated or oversized protocol message");
        }
        JsonNode message = JSON.readTree(bytes.toByteArray());
        if (!message.isObject() || !message.path("type").asText().equals(expectedType)
                || !message.path("version").isIntegralNumber() || message.path("version").asInt() != 1) {
            throw new IOException("unexpected protocol message");
        }
        return message;
    }

    void send(ObjectNode message) throws IOException {
        byte[] bytes = JSON.writeValueAsBytes(message);
        if (bytes.length > MAX_LINE) {
            throw new IOException("oversized protocol message");
        }
        output.write(bytes);
        output.write('\n');
        output.flush();
    }

    private byte[] fetch(String purpose, String method, String url, byte[] body, String contentType) {
        if (failure != null) {
            throw new DSSExternalResourceException("PDF broker protocol failed");
        }
        ObjectNode request = message("fetch").put("url", url).put("method", method).put("purpose", purpose);
        if (body != null) {
            request.put("body", body);
        }
        if (contentType != null) {
            request.put("content_type", contentType);
        }
        try {
            send(request);
            JsonNode response = read("fetched");
            if (!response.path("ok").isBoolean()) {
                throw new IOException("missing fetch outcome");
            }
            if (!response.path("ok").asBoolean()) {
                return null;
            }
            JsonNode value = response.path("body");
            if (!value.isTextual()) {
                throw new IOException("missing fetch body");
            }
            byte[] data = value.binaryValue();
            if (data.length > MAX_FETCH_BODY) {
                throw new IOException("oversized fetch response");
            }
            return data;
        } catch (IOException ex) {
            failure = ex;
            throw new DSSExternalResourceException("PDF broker protocol failed", ex);
        }
    }

    void check() throws IOException {
        if (failure != null) {
            throw failure;
        }
    }

    static ObjectNode message(String type) {
        return JSON.createObjectNode().put("type", type).put("version", 1);
    }

    DataLoader loader(String purpose) {
        return new BrokerLoader(purpose);
    }

    private final class BrokerLoader implements DataLoader {
        private final String purpose;
        private String contentType;

        BrokerLoader(String purpose) {
            this.purpose = purpose;
        }

        @Override
        public byte[] get(String url) {
            return fetch(purpose, "GET", url, null, null);
        }

        @Override
        public DataAndUrl get(List<String> urls) {
            for (String url : urls) {
                byte[] data = get(url);
                if (data != null && data.length > 0) {
                    return new DataAndUrl(url, data);
                }
            }
            return null;
        }

        @Override
        public byte[] post(String url, byte[] content) {
            return fetch(purpose, "POST", url, content, contentType);
        }

        @Override
        public void setContentType(String contentType) {
            this.contentType = contentType;
        }
    }
}
