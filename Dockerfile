FROM amazon/aws-cli@sha256:9ef589924a9d9df06193db6a57ef88c5ccae1d19a71c6ac545bec3915f34f520 AS awscli
FROM eclipse-temurin@sha256:29a28010cbba870b62ada5c495c258393aef8476c9ba886059de4901024bbd6b
COPY --from=awscli /usr/local/aws-cli /usr/local/aws-cli
RUN ln -s /usr/local/aws-cli/v2/current/bin/aws /usr/local/bin/aws \
    && mkdir -p /work /etc/doc-provenance/trust \
    && chown 65532:65532 /work
COPY bin/ /usr/local/bin/
COPY pdf/ /opt/doc-provenance/pdf/
COPY c2pa/ /opt/doc-provenance/c2pa/
ENV TMPDIR=/work \
    HOME=/work \
    DOCPROV_PDF_ENGINE=/usr/local/bin/doc-provenance-pdf \
    DOCPROV_C2PA_ENGINE=/opt/doc-provenance/c2pa/doc-provenance-c2pa
USER 65532:65532
VOLUME ["/work"]
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/doc-provenance"]
