package dev.docprovenance.pdf;

import eu.europa.esig.dss.enumerations.DigestAlgorithm;
import eu.europa.esig.dss.enumerations.SignatureAlgorithm;
import eu.europa.esig.dss.enumerations.SignatureLevel;
import eu.europa.esig.dss.model.DSSException;
import eu.europa.esig.dss.model.FileDocument;
import eu.europa.esig.dss.model.TimestampBinary;
import eu.europa.esig.dss.model.SignatureValue;
import eu.europa.esig.dss.model.x509.CertificateToken;
import eu.europa.esig.dss.pades.PAdESSignatureParameters;
import eu.europa.esig.dss.pades.signature.PAdESService;
import eu.europa.esig.dss.spi.validation.CommonCertificateVerifier;
import org.bouncycastle.asn1.ASN1ObjectIdentifier;
import org.bouncycastle.asn1.nist.NISTObjectIdentifiers;
import org.bouncycastle.asn1.x500.X500Name;
import org.bouncycastle.asn1.x509.AlgorithmIdentifier;
import org.bouncycastle.asn1.x509.AccessDescription;
import org.bouncycastle.asn1.x509.AuthorityInformationAccess;
import org.bouncycastle.asn1.x509.BasicConstraints;
import org.bouncycastle.asn1.x509.CRLDistPoint;
import org.bouncycastle.asn1.x509.CRLNumber;
import org.bouncycastle.asn1.x509.DistributionPoint;
import org.bouncycastle.asn1.x509.DistributionPointName;
import org.bouncycastle.asn1.x509.Extension;
import org.bouncycastle.asn1.x509.ExtendedKeyUsage;
import org.bouncycastle.asn1.x509.GeneralName;
import org.bouncycastle.asn1.x509.GeneralNames;
import org.bouncycastle.asn1.x509.KeyPurposeId;
import org.bouncycastle.asn1.x509.KeyUsage;
import org.bouncycastle.cert.jcajce.JcaX509CRLConverter;
import org.bouncycastle.cert.jcajce.JcaX509CertificateConverter;
import org.bouncycastle.cert.jcajce.JcaX509ExtensionUtils;
import org.bouncycastle.cert.jcajce.JcaX509v2CRLBuilder;
import org.bouncycastle.cert.jcajce.JcaX509v3CertificateBuilder;
import org.bouncycastle.cms.jcajce.JcaSignerInfoGeneratorBuilder;
import org.bouncycastle.operator.jcajce.JcaContentSignerBuilder;
import org.bouncycastle.operator.jcajce.JcaDigestCalculatorProviderBuilder;
import org.bouncycastle.tsp.TSPAlgorithms;
import org.bouncycastle.tsp.TimeStampRequestGenerator;
import org.bouncycastle.tsp.TimeStampResponseGenerator;
import org.bouncycastle.tsp.TimeStampTokenGenerator;
import org.bouncycastle.cert.jcajce.JcaCertStore;
import org.bouncycastle.cert.jcajce.JcaX509CertificateHolder;
import org.bouncycastle.cert.ocsp.CertificateID;
import org.bouncycastle.cert.ocsp.CertificateStatus;
import org.bouncycastle.cert.ocsp.OCSPRespBuilder;
import org.bouncycastle.cert.ocsp.jcajce.JcaBasicOCSPRespBuilder;

import java.math.BigInteger;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.Signature;
import java.security.cert.X509Certificate;
import java.time.Instant;
import java.util.Base64;
import java.util.Date;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;

public final class GenerateFixtures {
    static final String CRL_URL = "https://doc-provenance.invalid/signing.crl";
    static final String OCSP_URL = "https://doc-provenance.invalid/signing.ocsp";
    static final String TSA_CRL_URL = "https://doc-provenance.invalid/tsa.crl";
    private static final Date TIMESTAMP_TIME = Date.from(Instant.parse("2026-12-01T00:01:00Z"));
    private static final Date START = Date.from(Instant.parse("2024-01-01T00:00:00Z"));
    private static final Date SIGN_TIME = Date.from(Instant.parse("2026-12-01T00:00:00Z"));
    private static final Date END = Date.from(Instant.parse("2035-01-01T00:00:00Z"));

    public static void main(String[] args) throws Exception {
        Path directory = Path.of(args[0]);
        KeyPairGenerator generator = KeyPairGenerator.getInstance("RSA");
        generator.initialize(2048);
        KeyPair rootKey = generator.generateKeyPair();
        KeyPair signerKey = generator.generateKeyPair();
        X500Name rootName = new X500Name("CN=DocProvenance test signing CA");
        X509Certificate root = certificate(rootName, rootName, rootKey, rootKey, 1, null, false);
        X509Certificate signer = certificate(rootName, new X500Name("CN=Fixture signer"), rootKey, signerKey, 2, CRL_URL, false);
        Files.write(directory.resolve("signing.crl"), crl(root, rootKey, false));
        Files.write(directory.resolve("signing.ocsp"), ocsp(root, rootKey, signer));
        Files.write(directory.resolve("revoked.crl"), crl(root, rootKey, true));
        String pem = pem(root);
        var trust = Protocol.JSON.createObjectNode();
        trust.putArray("pdf_signer_roots").add(pem);
        Protocol.JSON.writeValue(directory.resolve("signing.json").toFile(), trust);
        var wrongTrust = Protocol.JSON.createObjectNode();
        wrongTrust.putArray("pdf_tsa_roots").add(pem);
        Protocol.JSON.writeValue(directory.resolve("wrong-role.json").toFile(), wrongTrust);

        PAdESService service = new PAdESService(new CommonCertificateVerifier(true));
        sign(directory, service, signerKey, signer, root, SignatureLevel.PAdES_BASELINE_B, "signed.pdf");

        KeyPair tsaRootKey = generator.generateKeyPair();
        KeyPair tsaKey = generator.generateKeyPair();
        X500Name tsaName = new X500Name("CN=DocProvenance test TSA CA");
        X509Certificate tsaRoot = certificate(tsaName, tsaName, tsaRootKey, tsaRootKey, 3, null, false);
        X509Certificate tsa = certificate(tsaName, new X500Name("CN=Fixture TSA"), tsaRootKey, tsaKey, 4, TSA_CRL_URL, true);
        Files.write(directory.resolve("tsa.crl"), crl(tsaRoot, tsaRootKey, false));
        trust.putArray("pdf_tsa_roots").add(pem(tsaRoot));
        Protocol.JSON.writeValue(directory.resolve("timestamp.json").toFile(), trust);
        service.setTspSource(tspSource(tsaKey, tsa, tsaRoot));
        sign(directory, service, signerKey, signer, root, SignatureLevel.PAdES_BASELINE_T, "timestamped.pdf");
        var parameters = new eu.europa.esig.dss.pades.PAdESTimestampParameters(DigestAlgorithm.SHA256);
        service.timestamp(new FileDocument(directory.resolve("signed.pdf").toFile()), parameters)
                .save(directory.resolve("document-timestamp.pdf").toString());
    }

    private static void sign(Path directory, PAdESService service, KeyPair signerKey, X509Certificate signer,
                             X509Certificate root, SignatureLevel level, String output) throws Exception {
        var document = new FileDocument(directory.resolve("unsigned.pdf").toFile());
        var token = new CertificateToken(signer);
        PAdESSignatureParameters params = new PAdESSignatureParameters();
        params.setSignatureLevel(level);
        params.setDigestAlgorithm(DigestAlgorithm.SHA256);
        params.setSigningCertificate(token);
        params.setCertificateChain(token, new CertificateToken(root));
        params.bLevel().setSigningDate(SIGN_TIME);
        Signature value = Signature.getInstance("SHA256withRSA");
        value.initSign(signerKey.getPrivate());
        value.update(service.getDataToSign(document, params).getBytes());
        service.signDocument(document, params, new SignatureValue(SignatureAlgorithm.RSA_SHA256, value.sign()))
                .save(directory.resolve(output).toString());
    }

    private static eu.europa.esig.dss.spi.x509.tsp.TSPSource tspSource(KeyPair key, X509Certificate tsa,
                                                                    X509Certificate root) throws Exception {
        var digests = new JcaDigestCalculatorProviderBuilder().build();
        var tsaInfo = new JcaSignerInfoGeneratorBuilder(digests)
                .build(new JcaContentSignerBuilder("SHA256withRSA").build(key.getPrivate()), tsa);
        var tokens = new TimeStampTokenGenerator(tsaInfo, digests.get(new AlgorithmIdentifier(NISTObjectIdentifiers.id_sha256)),
                new ASN1ObjectIdentifier("1.2.3.4.1"));
        tokens.addCertificates(new JcaCertStore(List.of(tsa, root)));
        var responses = new TimeStampResponseGenerator(tokens, TSPAlgorithms.ALLOWED);
        var counter = new AtomicInteger(1);
        return (algorithm, digest) -> {
            try {
                var generator = new TimeStampRequestGenerator();
                generator.setCertReq(true);
                var request = generator.generate(new ASN1ObjectIdentifier(algorithm.getOid()), digest);
                var response = responses.generateGrantedResponse(request, BigInteger.valueOf(counter.getAndIncrement()), TIMESTAMP_TIME);
                return new TimestampBinary(response.getTimeStampToken().getEncoded());
            } catch (Exception ex) {
                throw new DSSException("test TSA could not sign", ex);
            }
        };
    }

    private static byte[] crl(X509Certificate ca, KeyPair key, boolean revoked) throws Exception {
        var builder = new JcaX509v2CRLBuilder(ca, Date.from(Instant.parse("2026-12-02T00:00:00Z")));
        builder.setNextUpdate(END);
        builder.addExtension(Extension.cRLNumber, false, new CRLNumber(BigInteger.ONE));
        builder.addExtension(Extension.authorityKeyIdentifier, false, new JcaX509ExtensionUtils().createAuthorityKeyIdentifier(ca));
        if (revoked) {
            builder.addCRLEntry(BigInteger.TWO, SIGN_TIME, 1);
        }
        return new JcaX509CRLConverter().getCRL(
                builder.build(new JcaContentSignerBuilder("SHA256withRSA").build(key.getPrivate()))).getEncoded();
    }

    private static byte[] ocsp(X509Certificate ca, KeyPair key, X509Certificate target) throws Exception {
        var digests = new JcaDigestCalculatorProviderBuilder().build();
        var holder = new JcaX509CertificateHolder(ca);
        var builder = new JcaBasicOCSPRespBuilder(key.getPublic(), digests.get(CertificateID.HASH_SHA1));
        var id = new CertificateID(digests.get(CertificateID.HASH_SHA1), holder, target.getSerialNumber());
        Date issued = Date.from(Instant.parse("2026-12-02T00:00:00Z"));
        builder.addResponse(id, CertificateStatus.GOOD, issued, END, null);
        var response = builder.build(new JcaContentSignerBuilder("SHA256withRSA").build(key.getPrivate()),
                new org.bouncycastle.cert.X509CertificateHolder[]{holder}, issued);
        return new OCSPRespBuilder().build(OCSPRespBuilder.SUCCESSFUL, response).getEncoded();
    }

    private static String pem(X509Certificate root) throws Exception {
        return "-----BEGIN CERTIFICATE-----\n" + Base64.getMimeEncoder().encodeToString(root.getEncoded())
                + "\n-----END CERTIFICATE-----\n";
    }

    private static X509Certificate certificate(X500Name issuer, X500Name subject, KeyPair issuerKey,
                                               KeyPair key, long serial, String crlUrl, boolean tsa) throws Exception {
        boolean ca = crlUrl == null;
        var extensions = new JcaX509ExtensionUtils();
        var builder = new JcaX509v3CertificateBuilder(
                issuer, BigInteger.valueOf(serial), START, END, subject, key.getPublic());
        builder.addExtension(Extension.basicConstraints, true, new BasicConstraints(ca));
        builder.addExtension(Extension.keyUsage, true, new KeyUsage(
                ca ? KeyUsage.keyCertSign | KeyUsage.cRLSign : KeyUsage.digitalSignature | KeyUsage.nonRepudiation));
        builder.addExtension(Extension.subjectKeyIdentifier, false, extensions.createSubjectKeyIdentifier(key.getPublic()));
        builder.addExtension(Extension.authorityKeyIdentifier, false, extensions.createAuthorityKeyIdentifier(issuerKey.getPublic()));
        if (tsa) {
            builder.addExtension(Extension.extendedKeyUsage, true, new ExtendedKeyUsage(KeyPurposeId.id_kp_timeStamping));
        }
        if (CRL_URL.equals(crlUrl)) {
            builder.addExtension(Extension.authorityInfoAccess, false, new AuthorityInformationAccess(
                    AccessDescription.id_ad_ocsp, new GeneralName(GeneralName.uniformResourceIdentifier, OCSP_URL)));
        }
        if (!ca) {
            var name = new DistributionPointName(new GeneralNames(new GeneralName(GeneralName.uniformResourceIdentifier, crlUrl)));
            builder.addExtension(Extension.cRLDistributionPoints, false,
                    new CRLDistPoint(new DistributionPoint[]{new DistributionPoint(name, null, null)}));
        }
        return new JcaX509CertificateConverter().getCertificate(
                builder.build(new JcaContentSignerBuilder("SHA256withRSA").build(issuerKey.getPrivate())));
    }
}
