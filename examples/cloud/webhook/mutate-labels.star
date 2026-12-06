#!/usr/bin/env kite
# mutate-labels.star — Inject default labels into all deployments
#
# Usage:
#   kite run mutate-labels.star \
#       --var tls_cert=/tmp/cert.pem --var tls_key=/tmp/key.pem

def mutate(obj):
    # Use dot notation for reading, bracket indexing for in-place mutation
    printf("Mutating deployment %s/%s\n", obj.metadata.namespace, obj.metadata.name)
    if not obj.metadata.get("labels"):
        obj["metadata"]["labels"] = {}
    obj["metadata"]["labels"]["managed-by"] = "starkite"
    return obj

tls_cert = var_str("tls_cert", "/certs/tls.crt")
tls_key = var_str("tls_key", "/certs/tls.key")

printf("Starting mutation webhook on :9443...\n")
wh = k8s.webhook(
    port = 9443,
    tls_cert = tls_cert,
    tls_key = tls_key,
)
wh.mutate("/mutate", mutate)
wh.serve()
