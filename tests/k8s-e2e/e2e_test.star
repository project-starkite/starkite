#!/usr/bin/env kite
# e2e_test.star - End-to-end live Kubernetes suite for KinD cluster verification.

E2E_NS = "starkite-e2e"

def _assert(cond, msg):
    if not cond:
        fail("E2E assertion failed: " + msg)

def _reconcile_cm(obj):
    anns = obj.metadata.annotations if hasattr(obj.metadata, "annotations") and obj.metadata.annotations else {}
    if "e2e.starkite.io/reconciled" in anns:
        return None
    k8s.annotate("ConfigMap", obj.metadata.name, {"e2e.starkite.io/reconciled": "true"}, namespace=obj.metadata.namespace)
    return None

def _has_controller_annotation(obj):
    anns = obj.metadata.get("annotations") if hasattr(obj, "metadata") and obj.metadata else None
    if not anns:
        return False
    return anns.get("e2e.starkite.io/reconciled", "") == "true"

def _has_env_name_e2e(obj):
    data = obj.get("data")
    if not data:
        return False
    return data.get("ENV_NAME", "") == "e2e"

def _pod_restarted_or_terminated(obj):
    st = obj.get("status")
    if not st:
        return False
    statuses = st.get("containerStatuses", [])
    if not statuses:
        return False
    cs = statuses[0]
    if cs.get("restartCount", 0) >= 1:
        return True
    last = cs.get("lastState", {})
    if last and last.get("terminated"):
        return True
    return False

def _find_worker_node():
    nodes = k8s.list("Node")
    _assert(len(nodes) >= 2, "expected at least 2 KinD nodes")
    for n in nodes:
        labels = n.metadata.labels if hasattr(n.metadata, "labels") and n.metadata.labels else {}
        if "node-role.kubernetes.io/control-plane" not in labels:
            return n.metadata.name
    return nodes[0].metadata.name

def main():
    tmpdir = os.env("E2E_TMPDIR")
    _assert(tmpdir != "", "E2E_TMPDIR must be set by setup_kind.sh")

    print("==> [1/16] contexts, version, api_resources, whoami, can_i, explain")
    # 1. Contexts, cluster metadata, OpenAPI explain, and RBAC introspection
    ctxs = k8s.contexts()
    _assert(len(ctxs.current) > 0, "expected active kubeconfig context")
    _assert(len(ctxs.contexts) >= 1, "expected at least one kubeconfig context")

    ver = k8s.version()
    _assert(ver != None, "expected non-empty cluster version")
    _assert(len(k8s.api_resources()) > 0, "expected non-empty api_resources")

    me = k8s.whoami()
    _assert(len(me.username) > 0, "expected non-empty whoami username")

    can_create_pods = k8s.can_i("create", "pods")
    _assert(can_create_pods.allowed, "expected can_i(create, pods) allowed")

    exp = k8s.explain("Pod", field="spec.containers")
    _assert(exp.kind == "Pod" and "spec.containers" in exp.field, "expected Pod spec.containers explain")
    exp_nested = k8s.explain("Pod", field="spec.containers.ports.containerPort")
    _assert(exp_nested.type == "integer", "expected Pod.spec.containers.ports.containerPort type integer")

    # Isolated E2E namespace setup & guaranteed cleanup via explicit cleanup calls
    k8s.delete("Namespace", E2E_NS, ignore_not_found=True, wait=True)
    k8s.apply({
        "apiVersion": "v1",
        "kind": "Namespace",
        "metadata": {"name": E2E_NS},
    })

    print("==> [2/16] create_token")
    # 2. Bound ServiceAccount TokenRequest (k8s.admin)
    k8s.apply(k8s.obj.service_account(name="e2e-sa"), namespace=E2E_NS)
    tok = k8s.create_token("e2e-sa", namespace=E2E_NS, duration="10m")
    _assert(len(tok.token) > 20, "expected non-empty minted ServiceAccount JWT")
    _assert(len(tok.expiration_timestamp) > 0, "expected token expiration timestamp")

    print("==> [3/16] certificate_approve and certificate_deny")
    # 3. CSR approval & denial (k8s.admin)
    csr_b64 = fs.path(tmpdir + "/csr.b64").read_text()
    _assert(len(csr_b64) > 20, "expected generated PKCS#10 base64 CSR fixture")
    csr_app_name = "e2e-csr-approve"
    csr_den_name = "e2e-csr-deny"
    k8s.delete("CertificateSigningRequest", csr_app_name, ignore_not_found=True)
    k8s.delete("CertificateSigningRequest", csr_den_name, ignore_not_found=True)

    for csr_name in [csr_app_name, csr_den_name]:
        k8s.apply({
            "apiVersion": "certificates.k8s.io/v1",
            "kind": "CertificateSigningRequest",
            "metadata": {"name": csr_name},
            "spec": {
                "request": csr_b64,
                "signerName": "kubernetes.io/kube-apiserver-client",
                "expirationSeconds": 600,
                "usages": ["client auth"],
            },
        })

    app_res = k8s.certificate_approve(csr_app_name, reason="E2EApprove", message="approved in E2E")
    _assert(app_res.approved and not app_res.denied, "expected CSR approval")
    den_res = k8s.certificate_deny(csr_den_name, reason="E2EDeny", message="denied in E2E")
    _assert(den_res.denied and not den_res.approved, "expected CSR denial")
    k8s.delete("CertificateSigningRequest", csr_app_name, ignore_not_found=True)
    k8s.delete("CertificateSigningRequest", csr_den_name, ignore_not_found=True)

    print("==> [4/16] ConfigMap and Secret file/env/tls helpers + wait_for predicate")
    # 4. ConfigMap & Secret file/env/tls helpers + wait_for(predicate=...)
    cm = k8s.obj.config_map(
        name="e2e-cm",
        from_files={
            "app.conf": tmpdir + "/app.conf",
            "blob.bin": tmpdir + "/blob.bin",
        },
        from_env_file=tmpdir + "/app.env",
    )
    sec = k8s.obj.secret(
        name="e2e-tls",
        tls={
            "cert": tmpdir + "/tls.crt",
            "key": tmpdir + "/tls.key",
        },
    )
    k8s.apply(cm, namespace=E2E_NS)
    k8s.apply(sec, namespace=E2E_NS)

    got_cm = k8s.get("ConfigMap", "e2e-cm", namespace=E2E_NS)
    _assert("app.conf" in got_cm.data and got_cm.data["ENV_NAME"] == "e2e", "expected ConfigMap text + env data")
    _assert(hasattr(got_cm, "binaryData") and "blob.bin" in got_cm.binaryData, "expected ConfigMap binaryData")

    got_sec = k8s.get("Secret", "e2e-tls", namespace=E2E_NS)
    _assert(got_sec.type == "kubernetes.io/tls", "expected Secret kubernetes.io/tls type")
    _assert("tls.crt" in got_sec.data and "tls.key" in got_sec.data, "expected TLS cert and key in Secret")

    w_pred = k8s.wait_for("ConfigMap", "e2e-cm", namespace=E2E_NS, predicate=_has_env_name_e2e, timeout="30s")
    _assert(w_pred.ready, "expected wait_for custom predicate on ConfigMap to succeed")

    print("==> [5/16] list all_namespaces, delete labels, ignore_not_found")
    # 5. list(all_namespaces=True), batch delete(labels=...), delete(ignore_not_found=True)
    all_pods = k8s.list("pod", all_namespaces=True)
    has_ks = False
    for p in all_pods:
        if p.metadata.namespace == "kube-system":
            has_ks = True
            break
    _assert(has_ks, "expected list(all_namespaces=True) to include kube-system pods")

    for name in ["e2e-del-1", "e2e-del-2"]:
        k8s.apply(k8s.obj.config_map(name=name, data={"k": "v"}, labels={"e2e-batch": "yes"}), namespace=E2E_NS)
    del_batch = k8s.delete("ConfigMap", labels="e2e-batch=yes", namespace=E2E_NS, wait=True)
    _assert(del_batch.deleted and del_batch.count == 2, "expected batch label delete deleted=True and count == 2")

    del_nf = k8s.delete("ConfigMap", "non-existent-cm", namespace=E2E_NS, ignore_not_found=True)
    _assert(del_nf.not_found, "expected ignore_not_found=True struct.not_found == True")

    print("==> [6/16] Deployment + Service + rollout history/undo")
    # 6. Deployment + Service + rollout history/undo
    web_dep = k8s.obj.deployment(
        name="e2e-web",
        replicas=1,
        labels={"app": "e2e-web"},
        containers=[
            k8s.obj.container(
                name="web",
                image="busybox:1.36",
                ports=[k8s.obj.container_port(container_port=8080)],
                command=["sh", "-c", "mkdir -p /www && echo v1-body > /www/index.html && exec httpd -f -p 8080 -h /www"],
            ),
        ],
    )
    web_svc = k8s.obj.service(
        name="e2e-web",
        selector={"app": "e2e-web"},
        ports=[k8s.obj.service_port(port=80, target_port=8080)],
    )
    k8s.apply(web_dep, namespace=E2E_NS)
    k8s.apply(web_svc, namespace=E2E_NS)
    w_dep1 = k8s.wait_for("Deployment", "e2e-web", condition="available", namespace=E2E_NS, timeout="2m")
    _assert(w_dep1.ready, "expected e2e-web Deployment Available after apply")

    k8s.set_env("Deployment", "e2e-web", {"REV": "2"}, namespace=E2E_NS)
    rev2_ready = False
    for _ in range(45):
        rs = k8s.rollout("Deployment", "e2e-web", action="status", namespace=E2E_NS)
        if rs.complete and rs.observed_generation >= 2:
            rev2_ready = True
            break
        time.sleep("2s")
    _assert(rev2_ready, "expected revision 2 rollout completion after set_env")

    hist = k8s.rollout("Deployment", "e2e-web", action="history", namespace=E2E_NS)
    _assert(len(hist) >= 2, "expected rollout history with >= 2 revisions")

    k8s.rollout("Deployment", "e2e-web", action="undo", namespace=E2E_NS, wait=True)
    w_dep2 = k8s.wait_for("Deployment", "e2e-web", condition="available", namespace=E2E_NS, timeout="2m")
    _assert(w_dep2.ready, "expected e2e-web Deployment Available after rollout undo")

    web_pod = ""
    for _ in range(30):
        web_pods = k8s.list("pod", namespace=E2E_NS, labels="app=e2e-web")
        active_pods = [p for p in web_pods if p.status.phase == "Running" and not k8s.is_deleting(p)]
        if len(web_pods) == 1 and len(active_pods) == 1:
            web_pod = active_pods[0].metadata.name
            break
        if len(active_pods) > 0:
            web_pod = active_pods[0].metadata.name
        time.sleep("2s")
    _assert(web_pod != "", "expected active running e2e-web pod after rollout undo")

    print("==> [7/16] exec stdin and non-zero exit code")
    # 7. exec (stdin + exit code)
    ex1 = k8s.exec(web_pod, ["cat"], stdin="hello-from-stdin\n", namespace=E2E_NS, timeout="30s")
    _assert(ex1.code == 0 and "hello-from-stdin" in ex1.stdout, "expected stdin exec echo")

    ex2 = k8s.exec(web_pod, ["sh", "-c", "exit 7"], namespace=E2E_NS, timeout="30s")
    _assert(ex2.code == 7, "expected non-zero exec exit code 7")

    print("==> [8/16] cp single-file round-trip")
    # 8. cp single-file round-trip
    src_file = tmpdir + "/cp-src.txt"
    dst_file = tmpdir + "/cp-dst.txt"
    up_res = k8s.cp(web_pod, src_file, web_pod + ":/tmp/e2e-cp.txt", namespace=E2E_NS, timeout="30s")
    _assert(up_res.files >= 1 and up_res.bytes > 0, "expected cp upload count/bytes > 0")
    k8s.cp(web_pod, web_pod + ":/tmp/e2e-cp.txt", dst_file, namespace=E2E_NS, timeout="30s")
    _assert(fs.path(dst_file).read_text() == fs.path(src_file).read_text(), "expected cp round-trip content match")

    print("==> [9/16] workload logs deploy/...")
    # 9. Workload logs (deploy/... + all_containers=True)
    lg = k8s.logs("deploy/e2e-web", namespace=E2E_NS, all_containers=True, tail=20)
    _assert(type(lg) == "dict" and web_pod in lg, "expected workload logs dict keyed by pod")

    print("==> [10/16] port_forward svc/...")
    # 10. port_forward ("svc/...") + HTTP GET + clean stop
    pf = k8s.port_forward("svc/e2e-web", 80, namespace=E2E_NS)
    _assert(pf.local_port > 0, "expected bound local_port > 0")
    http_res = http.get("http://127.0.0.1:" + str(pf.local_port) + "/", timeout="10s")
    http_body = http_res.get_text()
    http_status = http_res.status_code
    pf.stop()
    _assert(http_status == 200 and "v1-body" in http_body, "expected port_forward HTTP 200 with v1-body")

    print("==> [11/16] top_nodes and top_pods")
    # 11. Metrics Server top_nodes & top_pods
    node_metrics = k8s.top_nodes()
    _assert(len(node_metrics) >= 2 and node_metrics[0].metrics_available, "expected live top_nodes metrics")

    pod_metrics_ok = False
    for _ in range(25):
        pm = k8s.top_pods(namespace=E2E_NS)
        for m in pm:
            if m.metrics_available:
                pod_metrics_ok = True
                break
        if pod_metrics_ok:
            break
        time.sleep("3s")
    _assert(pod_metrics_ok, "expected live top_pods metrics from Metrics Server")

    print("==> [12/16] debug_pod ephemeral and copy_to")
    # 12. debug_pod (ephemeral container + copy_to clone with cleanup)
    d_eph = k8s.debug_pod(
        web_pod,
        image="busybox:1.36",
        target_container="web",
        command=["sh", "-c", "echo eph-ok"],
        namespace=E2E_NS,
        timeout="2m",
    )
    _assert(d_eph.code == 0 and "eph-ok" in d_eph.stdout, "expected debug_pod ephemeral container output")

    d_copy = k8s.debug_pod(
        web_pod,
        image="busybox:1.36",
        copy_to="e2e-web-copy",
        share_processes=True,
        command=["sh", "-c", "echo copy-ok"],
        namespace=E2E_NS,
        timeout="2m",
    )
    _assert(d_copy.code == 0 and "copy-ok" in d_copy.stdout, "expected debug_pod copy_to output")
    _assert(d_copy.copied_from == web_pod and d_copy.cleaned_up, "expected copied_from and cleaned_up=True")

    print("==> [13/16] debug_node with guaranteed cleanup")
    # 13. debug_node (host mount + guaranteed cleanup check)
    worker_node = _find_worker_node()
    d_node = k8s.debug_node(
        worker_node,
        image="busybox:1.36",
        command=["sh", "-c", "test -d /host/etc && echo host-ok"],
        timeout="2m",
    )
    _assert(d_node.code == 0 and "host-ok" in d_node.stdout and d_node.cleaned_up, "expected debug_node /host/etc check and cleanup")

    def_pods = k8s.list("pod", namespace="default")
    for dp in def_pods:
        _assert(not dp.metadata.name.startswith("node-debugger-"), "orphaned node-debugger pod left in default namespace: " + dp.metadata.name)

    print("==> [14/16] triage failing pod")
    # 14. triage on deliberately failing pod
    crash_pod = k8s.obj.pod(
        name="e2e-crash",
        restart_policy="Always",
        containers=[
            k8s.obj.container(
                name="crash",
                image="busybox:1.36",
                command=["sh", "-c", "echo crash-boom >&2; sleep 1; exit 42"],
            ),
        ],
    )
    k8s.apply(crash_pod, namespace=E2E_NS)
    w_crash = k8s.wait_for("Pod", "e2e-crash", namespace=E2E_NS, predicate=_pod_restarted_or_terminated, timeout="90s")
    _assert(w_crash.ready, "expected e2e-crash pod to restart/terminate before triage")
    tr = None
    triage_ok = False
    for _ in range(10):
        tr = k8s.triage("pod", "e2e-crash", namespace=E2E_NS)
        if not tr.is_healthy and tr.exit_code == 42 and len(tr.guidance) > 0 and "crash-boom" in tr.previous_logs:
            triage_ok = True
            break
        time.sleep("2s")
    _assert(
        triage_ok,
        "expected triage to report exit_code=42 and previous_logs containing crash-boom, got reason=" + tr.primary_reason + " exit=" + str(tr.exit_code) + " prev=" + repr(tr.previous_logs),
    )
    k8s.delete("Pod", "e2e-crash", namespace=E2E_NS, ignore_not_found=True, wait=True)

    print("==> [15/16] evict, drain, uncordon")
    # 15. evict + drain + uncordon
    evict_pod = k8s.obj.pod(
        name="e2e-evict",
        containers=[
            k8s.obj.container(name="sleep", image="busybox:1.36", command=["sleep", "300"]),
        ],
    )
    k8s.apply(evict_pod, namespace=E2E_NS)
    w_ev = k8s.wait_for("Pod", "e2e-evict", namespace=E2E_NS, timeout="90s")
    _assert(w_ev.ready, "expected e2e-evict pod ready before eviction")
    ev_res = k8s.evict("e2e-evict", namespace=E2E_NS, grace_period=1)
    _assert(ev_res.evicted, "expected standalone pod eviction")

    drain_res = k8s.drain(worker_node, force=True, ignore_daemonsets=True, delete_emptydir_data=True, grace_period=5, timeout="2m")
    _assert(drain_res.node == worker_node and len(drain_res.errors) == 0, "expected clean worker node drain")
    k8s.uncordon(worker_node)
    uncordoned = k8s.get("Node", worker_node)
    _assert(not uncordoned.spec.get("unschedulable", False), "expected worker node schedulable after uncordon")

    print("==> [16/16] controller reconcile smoke test")
    # 16. Controller smoke test (ConfigMap reconcile)
    ctrl = k8s.controller("ConfigMap", namespace=E2E_NS, labels="e2e-ctrl=yes", auto_status=False)
    ctrl.on_reconcile(_reconcile_cm)
    ctrl.start()
    k8s.apply(k8s.obj.config_map(name="e2e-ctrl-cm", data={"mode": "live"}, labels={"e2e-ctrl": "yes"}), namespace=E2E_NS)
    w_ctrl = k8s.wait_for("ConfigMap", "e2e-ctrl-cm", namespace=E2E_NS, predicate=_has_controller_annotation, timeout="30s")
    _assert(w_ctrl.ready, "expected controller reconcile annotation on e2e-ctrl-cm")
    ctrl.stop()

    # Final namespace cleanup
    k8s.delete("Namespace", E2E_NS, ignore_not_found=True, wait=True)
    print("All live Kubernetes E2E checks passed!")
