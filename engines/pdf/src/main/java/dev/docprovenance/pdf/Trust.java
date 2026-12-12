package dev.docprovenance.pdf;

import com.fasterxml.jackson.databind.JsonNode;
import eu.europa.esig.dss.diagnostic.AbstractSignatureWrapper;
import eu.europa.esig.dss.diagnostic.SignatureWrapper;
import eu.europa.esig.dss.diagnostic.jaxb.XmlDigestAlgoAndValue;
import eu.europa.esig.dss.enumerations.DigestAlgorithm;
import eu.europa.esig.dss.enumerations.Indication;
import eu.europa.esig.dss.enumerations.SignatureLevel;
import eu.europa.esig.dss.model.x509.CertificateToken;
import eu.europa.esig.dss.simplereport.SimpleReport;
import eu.europa.esig.dss.spi.x509.CommonTrustedCertificateSource;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.cert.CertificateFactory;
import java.security.cert.X509Certificate;
import java.util.HashSet;
import java.util.HexFormat;
import java.util.Set;

record Trust(CommonTrustedCertificateSource source, Set<String> signerRoots, Set<String> tsaRoots) {
    private static final int MAX_CONFIG = 1024 * 1024;

    static Trust load(JsonNode request, java.nio.file.Path evidence) throws IOException, GeneralSecurityException {
        CommonTrustedCertificateSource source = new CommonTrustedCertificateSource();
        JsonNode trustPath = request.path("trust_config");
        if (trustPath.isMissingNode() || trustPath.isTextual() && trustPath.asText().isEmpty()) {
            return new Trust(source, Set.of(), Set.of());
        }
        var path = Worker.absolutePath(trustPath);
        if (Files.isSameFile(path, evidence)) {
            throw new IOException("evidence cannot be a trust configuration");
        }
        try (var stream = Files.newInputStream(path)) {
            byte[] bytes = stream.readNBytes(MAX_CONFIG + 1);
            if (bytes.length > MAX_CONFIG) {
                throw new IOException("oversized PDF trust configuration");
            }
            JsonNode config = Protocol.JSON.readTree(bytes);
            if (config == null || !config.isObject()) {
                throw new IOException("invalid PDF trust configuration");
            }
            Set<String> signer = addRoots(source, config.path("pdf_signer_roots"));
            Set<String> tsa = addRoots(source, config.path("pdf_tsa_roots"));
            return new Trust(source, signer, tsa);
        }
    }

    private static Set<String> addRoots(CommonTrustedCertificateSource source, JsonNode list)
            throws IOException, GeneralSecurityException {
        if (list.isMissingNode()) {
            return Set.of();
        }
        if (!list.isArray()) {
            throw new IOException("PDF roots must be an array");
        }
        HashSet<String> ids = new HashSet<>();
        CertificateFactory certFactory = CertificateFactory.getInstance("X.509");
        MessageDigest sha256 = MessageDigest.getInstance("SHA-256");
        for (JsonNode entry : list) {
            String pem = entry.asText();
            if (!entry.isTextual() || !pem.startsWith("-----BEGIN CERTIFICATE-----")) {
                throw new IOException("PDF root must be PEM encoded");
            }
            var cert = (X509Certificate) certFactory.generateCertificate(
                    new ByteArrayInputStream(pem.getBytes(StandardCharsets.US_ASCII)));
            if (cert.getBasicConstraints() < 0) {
                throw new IOException("PDF trust anchor must be a CA certificate");
            }
            source.addCertificate(new CertificateToken(cert));
            ids.add(HexFormat.of().formatHex(sha256.digest(cert.getEncoded())));
        }
        return Set.copyOf(ids);
    }

    boolean signer(SignatureWrapper signature) {
        return anchored(signature, signerRoots);
    }

    boolean timestamp(SimpleReport report, SignatureWrapper signature) {
        if (signature.getSignatureFormat() != SignatureLevel.PAdES_BASELINE_T) {
            return true;
        }
        return signature.getTLevelTimestamps().stream()
                .anyMatch(ts -> report.getIndication(ts.getId()) == Indication.PASSED && anchored(ts, tsaRoots));
    }

    private static boolean anchored(AbstractSignatureWrapper signature, Set<String> roots) {
        var chain = signature.getCertificateChain();
        if (!signature.isTrustedChain() || chain.isEmpty()) {
            return false;
        }
        XmlDigestAlgoAndValue digest = chain.getLast().getDigestAlgoAndValue();
        return digest != null && digest.getDigestMethod() == DigestAlgorithm.SHA256
                && digest.getDigestValue() != null && roots.contains(HexFormat.of().formatHex(digest.getDigestValue()));
    }
}
