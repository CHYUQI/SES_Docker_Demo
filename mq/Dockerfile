# SES-SPEC-v1.0.0-FROZEN: local verification image only.
FROM nats:2-alpine

# Inherit the official entrypoint. Keep stream creation in the backend.
CMD ["-js", "-sd", "/data", "-m", "8222"]
HEALTHCHECK --interval=5s --timeout=3s --start-period=5s --retries=5 \
    CMD ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8222/healthz"]
