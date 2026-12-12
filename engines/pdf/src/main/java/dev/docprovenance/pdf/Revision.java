package dev.docprovenance.pdf;

import eu.europa.esig.dss.diagnostic.SignatureWrapper;
import eu.europa.esig.dss.diagnostic.jaxb.XmlPDFLockDictionary;
import eu.europa.esig.dss.enumerations.CertificationPermission;

import java.math.BigInteger;
import java.util.List;

final class Revision {
    private Revision() {}

    static String status(SignatureWrapper signature, long size) {
        var pdf = signature.getPDFRevision();
        if (pdf == null || !pdf.isSignatureByteRangeValid()) {
            return "unknown";
        }
        if (!pdf.isPdfSignatureDictionaryConsistent()) {
            return "disallowed_update";
        }
        List<BigInteger> range = pdf.getSignatureByteRange();
        if (range.size() != 4 || range.getFirst().signum() != 0) {
            return "unknown";
        }
        int comparison = range.get(2).add(range.get(3)).compareTo(BigInteger.valueOf(size));
        if (comparison == 0) {
            return "covered";
        }
        if (comparison > 0 || !pdf.arePdfObjectModificationsDetected()) {
            return "unknown";
        }
        if (!pdf.getPdfUndefinedChanges().isEmpty() || !pdf.getPdfVisualDifferenceConcernedPages().isEmpty()
                || !pdf.getPdfPageDifferenceConcernedPages().isEmpty()
                || !pdf.getPdfAnnotationsOverlapConcernedPages().isEmpty()) {
            return "disallowed_update";
        }
        return permission(pdf.getDocMDPPermissions(), pdf.getFieldMDP(), pdf.getSigFieldLock(),
                pdf.getModifiedFieldNames(), !pdf.getPdfSignatureOrFormFillChanges().isEmpty(),
                !pdf.getPdfAnnotationChanges().isEmpty(), !pdf.getPdfExtensionChanges().isEmpty());
    }

    private static String permission(CertificationPermission policy, XmlPDFLockDictionary fieldMDP,
                                     XmlPDFLockDictionary lock, List<String> fields, boolean form,
                                     boolean annotations, boolean extensions) {
        if (policy == CertificationPermission.NO_CHANGE_PERMITTED && (form || annotations)
                || policy == CertificationPermission.MINIMAL_CHANGES_PERMITTED && annotations
                || locksFields(fieldMDP, fields) || locksFields(lock, fields)) {
            return "disallowed_update";
        }
        if (policy != null && !extensions && (form || annotations)
                && (!form || !fields.isEmpty() || fieldMDP == null && lock == null)) {
            return "allowed_update";
        }
        return "unknown";
    }

    private static boolean locksFields(XmlPDFLockDictionary lock, List<String> changed) {
        if (lock == null || lock.getAction() == null || changed.isEmpty()) {
            return false;
        }
        return switch (lock.getAction()) {
            case ALL -> true;
            case INCLUDE -> changed.stream().anyMatch(name -> matchesField(lock.getFields(), name));
            case EXCLUDE -> changed.stream().anyMatch(name -> !matchesField(lock.getFields(), name));
        };
    }

    private static boolean matchesField(List<String> fields, String name) {
        return fields.stream().anyMatch(field -> name.equals(field) || name.startsWith(field + "."));
    }
}
