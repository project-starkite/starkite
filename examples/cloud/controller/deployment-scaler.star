#!/usr/bin/env kite
# deployment-scaler.star — Enforces max replicas on labeled deployments
#
# Watches deployments with the label "enforce-max-replicas=true" and
# scales them down if they exceed the configured maximum.
#
# Usage:
#   kite run examples/cloud/controller/deployment-scaler.star
#   kite run examples/cloud/controller/deployment-scaler.star --var max_replicas=5

max_replicas = var_int("max_replicas", 3)

def reconcile(obj):
    replicas = obj.spec.replicas
    if replicas == None:
        replicas = 1

    if replicas > max_replicas:
        printf("[SCALE DOWN] %s/%s from %d to %d replicas\n",
            obj.metadata.namespace, obj.metadata.name, replicas, max_replicas)
        k8s.apply({
            "apiVersion": "apps/v1",
            "kind": "Deployment",
            "metadata": {
                "name": obj.metadata.name,
                "namespace": obj.metadata.namespace,
            },
            "spec": {"replicas": max_replicas},
        })
    else:
        printf("[OK] %s/%s has %d replicas (max: %d)\n",
            obj.metadata.namespace, obj.metadata.name, replicas, max_replicas)

def on_delete(obj):
    printf("[DELETED] %s/%s\n", obj.metadata.namespace, obj.metadata.name)

printf("Enforcing max %d replicas on deployments with label enforce-max-replicas=true...\n", max_replicas)
ctrl = k8s.controller("deployments",
    labels = "enforce-max-replicas=true",
    poll = "1m",
)
ctrl.on_reconcile(reconcile)
ctrl.on_delete(on_delete)
ctrl.run()
