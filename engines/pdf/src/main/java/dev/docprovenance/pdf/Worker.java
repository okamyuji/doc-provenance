package dev.docprovenance.pdf;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import eu.europa.esig.dss.diagnostic.SignatureWrapper;
import eu.europa.esig.dss.enumerations.DigestAlgorithm;
import eu.europa.esig.dss.enumerations.Indication;
import eu.europa.esig.dss.enumerations.SignatureLevel;
import eu.europa.esig.dss.enumerations.SubIndication;
import eu.europa.esig.dss.model.FileDocument;
import eu.europa.esig.dss.pades.validation.PDFDocumentValidator;
import eu.europa.esig.dss.service.crl.OnlineCRLSource;
import eu.europa.esig.dss.service.ocsp.OnlineOCSPSource;
import eu.europa.esig.dss.simplereport.SimpleReport;
import eu.europa.esig.dss.spi.policy.SignaturePolicyProvider;
import eu.europa.esig.dss.spi.validation.CommonCertificateVerifier;
import eu.europa.esig.dss.spi.x509.aia.DefaultAIASource;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.security.GeneralSecurityException;
import java.time.Instant;
import java.util.Date;
import java.util.List;

public final class Worker {
    public static void main(String[] args) throws IOException {
        Protocol channel = new Protocol(System.in, System.out);
        ObjectNode result;
        try {
            result = new Worker().verify(channel);
        } catch (IOException | GeneralSecurityException | RuntimeException ex) {
            // Parser errors can contain paths and input data.
            result = result("blocked");
        }
        channel.send(result);
    }

    private ObjectNode verify(Protocol channel) throws IOException, GeneralSecurityException {
        JsonNode request = channel.read("verify");
        Path path = absolutePath(request.path("path"));
        Instant time = Instant.parse(request.path("verification_time").asText());
        Trust trust = Trust.load(request, path);
        PDFDocumentValidator verifier = new PDFDocumentValidator(new FileDocument(path.toFile()));
        verifier.setValidationTime(Date.from(time));
        verifier.setDefaultDigestAlgorithm(DigestAlgorithm.SHA256);
        verifier.setSignaturePolicyProvider(new SignaturePolicyProvider());
        verifier.setCertificateVerifier(certificateVerifier(channel, trust));
        var reports = verifier.validateDocument();
        channel.check();
        List<SignatureWrapper> signatures = reports.getDiagnosticData().getSignatures();
        if (signatures.isEmpty()) {
            return result("missing");
        }
        ObjectNode output = result("valid");
        ArrayNode array = (ArrayNode) output.get("signatures");
        long size = Files.size(path);
        for (SignatureWrapper signature : signatures) {
            array.add(signatureResult(reports.getSimpleReport(), signature, trust, size));
        }
        return output;
    }

    private static CommonCertificateVerifier certificateVerifier(Protocol channel, Trust trust) {
        CommonCertificateVerifier verifier = new CommonCertificateVerifier(true);
        verifier.setTrustedCertSources(trust.source());
        verifier.setCheckRevocationForUntrustedChains(false);
        DefaultAIASource aia = new DefaultAIASource(channel.loader("aia"));
        aia.setAcceptedProtocols(List.of(eu.europa.esig.dss.spi.client.http.Protocol.HTTP, eu.europa.esig.dss.spi.client.http.Protocol.HTTPS));
        verifier.setAIASource(aia);
        verifier.setCrlSource(new OnlineCRLSource(channel.loader("crl")));
        var ocspLoader = channel.loader("ocsp");
        ocspLoader.setContentType("application/ocsp-request");
        verifier.setOcspSource(new OnlineOCSPSource(ocspLoader));
        return verifier;
    }

    private static ObjectNode signatureResult(SimpleReport report, SignatureWrapper signature, Trust trust, long size) {
        String id = signature.getId();
        Indication indication = report.getIndication(id);
        SubIndication sub = report.getSubIndication(id);
        String nativeStatus = indication == Indication.TOTAL_PASSED || indication == Indication.TOTAL_FAILED
                ? indication.name() : "INDETERMINATE";
        String revision = Revision.status(signature, size);
        String status = "indeterminate";
        String reason = sub == null ? "" : sub.name();
        if (indication == Indication.TOTAL_FAILED) {
            status = "invalid";
        } else if (!supported(signature.getSignatureFormat())) {
            reason = "UNSUPPORTED_PDF_SIGNATURE_PROFILE";
        } else if (signature.isSignatureIntact() && signature.isSignatureValid()) {
            if (!trust.signer(signature)) {
                status = "untrusted";
                reason = "PDF_SIGNER_TRUST_NOT_ESTABLISHED";
            } else if (indication == Indication.TOTAL_PASSED && trust.timestamp(report, signature)) {
                status = "verified";
            } else if (indication == Indication.TOTAL_PASSED) {
                reason = "PDF_TIMESTAMP_TRUST_NOT_ESTABLISHED";
            }
        }

        ObjectNode item = Protocol.JSON.createObjectNode().put("status", status)
                .put("spec_status", nativeStatus).put("current_revision", revision);
        if (!reason.isEmpty()) {
            item.put("code", reason);
        }
        return item;
    }

    private static boolean supported(SignatureLevel format) {
        return format == SignatureLevel.PAdES_BASELINE_B || format == SignatureLevel.PAdES_BASELINE_T;
    }

    static Path absolutePath(JsonNode value) throws IOException {
        Path path = Path.of(value.asText());
        if (!value.isTextual() || !path.isAbsolute() || !Files.isRegularFile(path, LinkOption.NOFOLLOW_LINKS)) {
            throw new IOException("invalid input file");
        }
        return path;
    }

    private static ObjectNode result(String stage) {
        ObjectNode result = Protocol.message("result").put("stage", stage).put("engine_version", "dss-6.5.1");
        result.putArray("signatures");
        return result;
    }
}
