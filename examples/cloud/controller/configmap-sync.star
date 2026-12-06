#!/usr/bin/env kite
# configmap-sync.star — Watches ConfigMaps and logs all changes
#
# Usage:
#   kite run examples/cloud/controller/configmap-sync.star
#   kite run examples/cloud/controller/configmap-sync.star --var namespace=my-ns

ns = var_str("namespace", "default")

def on_create(obj):
    data = obj.data
    keys = len(data) if data != None else 0
    printf("[CREATED] ConfigMap %s/%s with %d keys\n", obj.metadata.namespace, obj.metadata.name, keys)

def on_update(old, new):
    printf("[UPDATED] ConfigMap %s/%s\n", new.metadata.namespace, new.metadata.name)

def on_delete(obj):
    printf("[DELETED] ConfigMap %s/%s\n", obj.metadata.namespace, obj.metadata.name)

printf("Watching ConfigMaps in namespace %s...\n", ns)
ctrl = k8s.controller("configmaps", namespace = ns)
ctrl.on_create(on_create)
ctrl.on_update(on_update)
ctrl.on_delete(on_delete)
ctrl.run()
