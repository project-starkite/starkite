package k8s

import (
	"testing"

	"go.starlark.net/starlark"
)

func dictLookupPath(t *testing.T, v starlark.Value, path ...string) starlark.Value {
	t.Helper()
	cur := v
	for _, key := range path {
		d, ok := cur.(*starlark.Dict)
		if !ok {
			t.Fatalf("expected *starlark.Dict before key %q, got %T", key, cur)
		}
		next, found, err := d.Get(starlark.String(key))
		if err != nil {
			t.Fatalf("dict.Get(%q) error: %v", key, err)
		}
		if !found {
			t.Fatalf("missing key %q along path %v in %v", key, path, d)
		}
		cur = next
	}
	return cur
}

func makeStarlarkDict(pairs ...any) *starlark.Dict {
	d := starlark.NewDict(len(pairs) / 2)
	for i := 0; i+1 < len(pairs); i += 2 {
		k := pairs[i].(string)
		switch val := pairs[i+1].(type) {
		case string:
			_ = d.SetKey(starlark.String(k), starlark.String(val))
		case int:
			_ = d.SetKey(starlark.String(k), starlark.MakeInt(val))
		case bool:
			_ = d.SetKey(starlark.String(k), starlark.Bool(val))
		case starlark.Value:
			_ = d.SetKey(starlark.String(k), val)
		}
	}
	return d
}

func TestV137_NewConstructorsAndAliases(t *testing.T) {
	ctors := ObjConstructors()
	for _, required := range []string{
		"workload", "pod_group", "composite_pod_group",
		"volume_attributes_class", "vac", "csi_driver", "csi_storage_capacity",
		"endpoint_slice", "ingress_class", "service_cidr", "ip_address",
		"runtime_class", "lease", "lease_candidate",
		"certificate_signing_request", "csr", "cluster_trust_bundle", "pod_certificate_request",
		"device_taint_rule", "flow_schema", "priority_level_configuration",
	} {
		if _, ok := ctors[required]; !ok {
			t.Errorf("missing k8s.obj.%s constructor", required)
		}
	}

	// 1. Workload-Aware Scheduling: Workload, PodGroup, CompositePodGroup
	wl := mustKubeResource(t, workloadSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("train-wl")},
		{starlark.String("controller_ref"), makeStarlarkDict("api_group", "batch", "kind", "Job", "name", "trainer")},
		{starlark.String("pod_group_templates"), starlark.NewList([]starlark.Value{
			makeStarlarkDict(
				"name", "workers",
				"scheduling_policy", makeStarlarkDict("gang", makeStarlarkDict("min_count", 8)),
				"priority_class_name", "high-prio",
			),
		})},
	})
	wlDict := wl.ToDict()
	if dictLookupPath(t, wlDict, "apiVersion") != starlark.String("scheduling.k8s.io/v1beta1") {
		t.Errorf("Workload apiVersion = %v", dictLookupPath(t, wlDict, "apiVersion"))
	}
	if dictLookupPath(t, wlDict, "spec", "controllerRef", "apiGroup") != starlark.String("batch") {
		t.Errorf("Workload controllerRef.apiGroup = %v", dictLookupPath(t, wlDict, "spec", "controllerRef"))
	}
	tmpl0 := dictLookupPath(t, wlDict, "spec", "podGroupTemplates").(*starlark.List).Index(0)
	if dictLookupPath(t, tmpl0, "schedulingPolicy", "gang", "minCount") != starlark.MakeInt(8) {
		t.Errorf("Workload podGroupTemplates[0] = %v", tmpl0)
	}

	pg := mustKubeResource(t, podGroupSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("pg-0")},
		{starlark.String("workload_ref"), makeStarlarkDict("workload_name", "train-wl", "template_name", "workers")},
		{starlark.String("scheduling_policy"), makeStarlarkDict("gang", makeStarlarkDict("min_count", 4))},
		{starlark.String("disruption_mode"), makeStarlarkDict("all", starlark.NewDict(0))},
	})
	if dictLookupPath(t, pg.ToDict(), "spec", "workloadRef", "workloadName") != starlark.String("train-wl") {
		t.Errorf("PodGroup spec unexpected: %v", pg.ToDict())
	}

	cpg := mustKubeResource(t, compositePodGroupSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("cpg-0")},
		{starlark.String("workload_ref"), makeStarlarkDict("workload_name", "train-wl", "template_name", "hierarchy")},
		{starlark.String("scheduling_policy"), makeStarlarkDict("gang", makeStarlarkDict("min_group_count", 2))},
	})
	if dictLookupPath(t, cpg.ToDict(), "apiVersion") != starlark.String("scheduling.k8s.io/v1alpha3") {
		t.Errorf("CompositePodGroup apiVersion unexpected: %v", cpg.ToDict())
	}

	// 2. Top-level resources without spec wrapper: VolumeAttributesClass, CSIStorageCapacity, EndpointSlice, RuntimeClass
	vac := mustKubeResource(t, volumeAttributesClassSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("fast-io")},
		{starlark.String("driver_name"), starlark.String("ebs.csi.aws.com")},
		{starlark.String("parameters"), makeStarlarkDict("iops_per_gb", "50")},
	})
	vacDict := vac.ToDict()
	if _, hasSpec, _ := vacDict.Get(starlark.String("spec")); hasSpec {
		t.Errorf("VolumeAttributesClass must not wrap fields under spec: %v", vacDict)
	}
	if dictLookupPath(t, vacDict, "parameters", "iops_per_gb") != starlark.String("50") {
		t.Errorf("VolumeAttributesClass.parameters keys must not be camelized: %v", vacDict)
	}

	csc := mustKubeResource(t, csiStorageCapacitySchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("cap-1")},
		{starlark.String("storage_class_name"), starlark.String("gp3")},
		{starlark.String("capacity"), starlark.String("100Gi")},
		{starlark.String("node_topology"), makeStarlarkDict("match_labels", makeStarlarkDict("topology.kubernetes.io/zone", "us-east-1a"))},
	})
	if _, hasSpec, _ := csc.ToDict().Get(starlark.String("spec")); hasSpec {
		t.Errorf("CSIStorageCapacity must be top-level: %v", csc.ToDict())
	}
	if dictLookupPath(t, csc.ToDict(), "nodeTopology", "matchLabels", "topology.kubernetes.io/zone") != starlark.String("us-east-1a") {
		t.Errorf("CSIStorageCapacity nodeTopology unexpected: %v", csc.ToDict())
	}

	es := mustKubeResource(t, endpointSliceSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("web-1")},
		{starlark.String("address_type"), starlark.String("IPv4")},
		{starlark.String("endpoints"), starlark.NewList([]starlark.Value{
			makeStarlarkDict("addresses", starlark.NewList([]starlark.Value{starlark.String("10.0.0.5")}), "node_name", "node-a"),
		})},
		{starlark.String("ports"), starlark.NewList([]starlark.Value{
			makeStarlarkDict("port", 8080, "app_protocol", "http"),
		})},
	})
	if dictLookupPath(t, es.ToDict(), "addressType") != starlark.String("IPv4") {
		t.Errorf("EndpointSlice missing top-level addressType: %v", es.ToDict())
	}
	esPort0 := dictLookupPath(t, es.ToDict(), "ports").(*starlark.List).Index(0)
	if dictLookupPath(t, esPort0, "appProtocol") != starlark.String("http") {
		t.Errorf("EndpointSlice port appProtocol not normalized: %v", esPort0)
	}
	esEnd0 := dictLookupPath(t, es.ToDict(), "endpoints").(*starlark.List).Index(0)
	if dictLookupPath(t, esEnd0, "nodeName") != starlark.String("node-a") {
		t.Errorf("EndpointSlice endpoint nodeName not normalized: %v", esEnd0)
	}

	rc := mustKubeResource(t, runtimeClassSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("gvisor")},
		{starlark.String("handler"), starlark.String("runsc")},
		{starlark.String("overhead"), makeStarlarkDict("pod_fixed", makeStarlarkDict("cpu", "250m"))},
	})
	if dictLookupPath(t, rc.ToDict(), "handler") != starlark.String("runsc") ||
		dictLookupPath(t, rc.ToDict(), "overhead", "podFixed", "cpu") != starlark.String("250m") {
		t.Errorf("RuntimeClass unexpected: %v", rc.ToDict())
	}

	// 3. Networking, CSI, Coordination, Certificates, DRA, FlowControl
	ic := mustKubeResource(t, ingressClassSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("nginx")},
		{starlark.String("controller"), starlark.String("k8s.io/ingress-nginx")},
		{starlark.String("parameters"), makeStarlarkDict("api_group", "k8s.example.com", "kind", "IngressParams", "name", "global")},
	})
	if dictLookupPath(t, ic.ToDict(), "spec", "parameters", "apiGroup") != starlark.String("k8s.example.com") {
		t.Errorf("IngressClass unexpected: %v", ic.ToDict())
	}

	sc := mustKubeResource(t, serviceCIDRSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("extra-cidr")},
		{starlark.String("cidrs"), starlark.NewList([]starlark.Value{starlark.String("10.97.0.0/16")})},
	})
	if dictLookupPath(t, sc.ToDict(), "apiVersion") != starlark.String("networking.k8s.io/v1") {
		t.Errorf("ServiceCIDR apiVersion unexpected: %v", sc.ToDict())
	}

	ip := mustKubeResource(t, ipAddressSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("10.96.0.10")},
		{starlark.String("parent_ref"), makeStarlarkDict("resource", "services", "namespace", "default", "name", "api")},
	})
	if dictLookupPath(t, ip.ToDict(), "spec", "parentRef", "name") != starlark.String("api") {
		t.Errorf("IPAddress unexpected: %v", ip.ToDict())
	}

	csi := mustKubeResource(t, csiDriverSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("csi.example.com")},
		{starlark.String("attach_required"), starlark.False},
		{starlark.String("token_requests"), starlark.NewList([]starlark.Value{
			makeStarlarkDict("audience", "vault", "expiration_seconds", 3600),
		})},
	})
	tr0 := dictLookupPath(t, csi.ToDict(), "spec", "tokenRequests").(*starlark.List).Index(0)
	if dictLookupPath(t, tr0, "expirationSeconds") != starlark.MakeInt(3600) {
		t.Errorf("CSIDriver tokenRequests unexpected: %v", tr0)
	}

	lease := mustKubeResource(t, leaseSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("ctrl-leader")},
		{starlark.String("holder_identity"), starlark.String("pod-a")},
		{starlark.String("lease_duration_seconds"), starlark.MakeInt(15)},
	})
	if dictLookupPath(t, lease.ToDict(), "spec", "holderIdentity") != starlark.String("pod-a") {
		t.Errorf("Lease unexpected: %v", lease.ToDict())
	}

	lc := mustKubeResource(t, leaseCandidateSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("cand-1")},
		{starlark.String("lease_name"), starlark.String("ctrl-leader")},
		{starlark.String("binary_version"), starlark.String("1.37.0")},
		{starlark.String("strategy"), starlark.String("OldestEmulationVersion")},
	})
	if dictLookupPath(t, lc.ToDict(), "apiVersion") != starlark.String("coordination.k8s.io/v1beta1") {
		t.Errorf("LeaseCandidate unexpected: %v", lc.ToDict())
	}

	csr := mustKubeResource(t, csrSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("my-csr")},
		{starlark.String("request"), starlark.String("LS0t")},
		{starlark.String("signer_name"), starlark.String("kubernetes.io/kube-apiserver-client")},
	})
	ctb := mustKubeResource(t, clusterTrustBundleSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("mesh-ca")},
		{starlark.String("signer_name"), starlark.String("mesh.example.com/signer")},
		{starlark.String("trust_bundle"), starlark.String("-----BEGIN CERTIFICATE-----")},
	})
	pcr := mustKubeResource(t, podCertificateRequestSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("pod-cert-1")},
		{starlark.String("signer_name"), starlark.String("mesh.example.com/signer")},
		{starlark.String("pod_name"), starlark.String("web-0")},
		{starlark.String("pod_uid"), starlark.String("uid-1")},
		{starlark.String("service_account_name"), starlark.String("web")},
		{starlark.String("service_account_uid"), starlark.String("sa-uid-1")},
		{starlark.String("node_name"), starlark.String("worker-1")},
		{starlark.String("node_uid"), starlark.String("node-uid-1")},
		{starlark.String("stub_pkcs10_request"), starlark.String("Y3Ny")},
		{starlark.String("unverified_user_annotations"), makeStarlarkDict("custom_key", "v1")},
	})
	if dictLookupPath(t, csr.ToDict(), "apiVersion") != starlark.String("certificates.k8s.io/v1") ||
		dictLookupPath(t, ctb.ToDict(), "spec", "trustBundle") != starlark.String("-----BEGIN CERTIFICATE-----") ||
		dictLookupPath(t, pcr.ToDict(), "spec", "stubPKCS10Request") != starlark.String("Y3Ny") ||
		dictLookupPath(t, pcr.ToDict(), "spec", "unverifiedUserAnnotations", "custom_key") != starlark.String("v1") {
		t.Fatalf("certificate resources unexpected")
	}

	dtr := mustKubeResource(t, deviceTaintRuleSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("drain-gpu-0")},
		{starlark.String("device_selector"), makeStarlarkDict("driver", "gpu.example.com", "pool", "p0", "device", "gpu-0")},
		{starlark.String("taint"), makeStarlarkDict("key", "maintenance", "effect", "NoSchedule")},
	})
	if dictLookupPath(t, dtr.ToDict(), "spec", "deviceSelector", "driver") != starlark.String("gpu.example.com") {
		t.Errorf("DeviceTaintRule unexpected: %v", dtr.ToDict())
	}

	fs := mustKubeResource(t, flowSchemaSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("exempt-system")},
		{starlark.String("priority_level_configuration"), makeStarlarkDict("name", "exempt")},
		{starlark.String("matching_precedence"), starlark.MakeInt(10)},
	})
	plc := mustKubeResource(t, priorityLevelConfigurationSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("workloads-high")},
		{starlark.String("type"), starlark.String("Limited")},
		{starlark.String("limited"), makeStarlarkDict("nominal_concurrency_shares", 30)},
	})
	if dictLookupPath(t, fs.ToDict(), "apiVersion") != starlark.String("flowcontrol.apiserver.k8s.io/v1") ||
		dictLookupPath(t, plc.ToDict(), "spec", "limited", "nominalConcurrencyShares") != starlark.MakeInt(30) {
		t.Fatalf("flowcontrol resources unexpected")
	}
}

func TestV137_ExistingSchemaExpandedFields(t *testing.T) {
	probe := mustKubeResource(t, probeSchema, []starlark.Tuple{
		{starlark.String("grpc"), makeStarlarkDict("port", 9090, "service", "health")},
		{starlark.String("termination_grace_period_seconds"), starlark.MakeInt(5)},
	})
	cont := mustKubeResource(t, containerSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("app")},
		{starlark.String("image"), starlark.String("nginx:1.28")},
		{starlark.String("liveness_probe"), probe},
		{starlark.String("lifecycle"), makeStarlarkDict("pre_stop", makeStarlarkDict("exec", makeStarlarkDict("command", starlark.NewList([]starlark.Value{starlark.String("sleep"), starlark.String("5")}))))},
		{starlark.String("termination_message_policy"), starlark.String("FallbackToLogsOnError")},
	})
	if dictLookupPath(t, cont.ToDict(), "livenessProbe", "grpc", "port") != starlark.MakeInt(9090) ||
		dictLookupPath(t, cont.ToDict(), "terminationMessagePolicy") != starlark.String("FallbackToLogsOnError") ||
		dictLookupPath(t, cont.ToDict(), "lifecycle", "preStop") == nil {
		t.Fatalf("container/probe fields unexpected: %v", cont.ToDict())
	}

	dep := mustKubeResource(t, deploymentSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("gpu-app")},
		{starlark.String("runtime_class_name"), starlark.String("gvisor")},
		{starlark.String("scheduling_group"), makeStarlarkDict("pod_group_name", "pg-0")},
		{starlark.String("termination_grace_period_seconds"), starlark.MakeInt(30)},
		{starlark.String("share_process_namespace"), starlark.True},
		{starlark.String("scheduling_gates"), starlark.NewList([]starlark.Value{makeStarlarkDict("name", "gate-1")})},
		{starlark.String("readiness_gates"), starlark.NewList([]starlark.Value{makeStarlarkDict("condition_type", "CustomReady")})},
		{starlark.String("image_pull_secrets"), starlark.NewList([]starlark.Value{makeStarlarkDict("name", "regcred")})},
		{starlark.String("os"), makeStarlarkDict("name", "linux")},
		{starlark.String("topology_spread_constraints"), starlark.NewList([]starlark.Value{
			makeStarlarkDict("max_skew", 1, "topology_key", "topology.kubernetes.io/zone", "when_unsatisfiable", "DoNotSchedule"),
		})},
		{starlark.String("containers"), starlark.NewList([]starlark.Value{cont})},
	})
	podSpec := dictLookupPath(t, dep.ToDict(), "spec", "template", "spec")
	if dictLookupPath(t, podSpec, "runtimeClassName") != starlark.String("gvisor") ||
		dictLookupPath(t, podSpec, "schedulingGroup", "podGroupName") != starlark.String("pg-0") ||
		dictLookupPath(t, podSpec, "terminationGracePeriodSeconds") != starlark.MakeInt(30) ||
		dictLookupPath(t, podSpec, "shareProcessNamespace") != starlark.True {
		t.Fatalf("Deployment podSpec v1.37 fields unexpected: %v", podSpec)
	}
	rg0 := dictLookupPath(t, podSpec, "readinessGates").(*starlark.List).Index(0)
	if dictLookupPath(t, rg0, "conditionType") != starlark.String("CustomReady") {
		t.Fatalf("readinessGates not normalized: %v", rg0)
	}

	pvc := mustKubeResource(t, pvcSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("data")},
		{starlark.String("storage"), starlark.String("10Gi")},
		{starlark.String("volume_attributes_class_name"), starlark.String("fast-io")},
	})
	if dictLookupPath(t, pvc.ToDict(), "spec", "volumeAttributesClassName") != starlark.String("fast-io") {
		t.Errorf("PVC volumeAttributesClassName unexpected: %v", pvc.ToDict())
	}

	svc := mustKubeResource(t, serviceSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("dual")},
		{starlark.String("ip_families"), starlark.NewList([]starlark.Value{starlark.String("IPv4"), starlark.String("IPv6")})},
		{starlark.String("ip_family_policy"), starlark.String("PreferDualStack")},
		{starlark.String("internal_traffic_policy"), starlark.String("Local")},
		{starlark.String("external_traffic_policy"), starlark.String("Local")},
		{starlark.String("load_balancer_class"), starlark.String("service.k8s.aws/nlb")},
	})
	if dictLookupPath(t, svc.ToDict(), "spec", "ipFamilyPolicy") != starlark.String("PreferDualStack") ||
		dictLookupPath(t, svc.ToDict(), "spec", "loadBalancerClass") != starlark.String("service.k8s.aws/nlb") {
		t.Errorf("Service v1.37 fields unexpected: %v", svc.ToDict())
	}

	sts := mustKubeResource(t, statefulSetSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("db")},
		{starlark.String("persistent_volume_claim_retention_policy"), makeStarlarkDict("when_deleted", "Delete", "when_scaled", "Retain")},
		{starlark.String("ordinals"), makeStarlarkDict("start", 2)},
	})
	if dictLookupPath(t, sts.ToDict(), "spec", "persistentVolumeClaimRetentionPolicy", "whenDeleted") != starlark.String("Delete") {
		t.Errorf("StatefulSet PVC retention policy unexpected: %v", sts.ToDict())
	}

	job := mustKubeResource(t, jobSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("idx-job")},
		{starlark.String("completion_mode"), starlark.String("Indexed")},
		{starlark.String("backoff_limit_per_index"), starlark.MakeInt(2)},
		{starlark.String("max_failed_indexes"), starlark.MakeInt(1)},
		{starlark.String("managed_by"), starlark.String("batch.example.com/custom")},
		{starlark.String("pod_failure_policy"), makeStarlarkDict("rules", starlark.NewList([]starlark.Value{makeStarlarkDict("action", "FailJob")}))},
		{starlark.String("success_policy"), makeStarlarkDict("rules", starlark.NewList([]starlark.Value{makeStarlarkDict("succeeded_count", 1)}))},
		{starlark.String("scheduling"), makeStarlarkDict("scheduling_policy", makeStarlarkDict("gang", makeStarlarkDict("min_count", 2)))},
	})
	if dictLookupPath(t, job.ToDict(), "spec", "completionMode") != starlark.String("Indexed") ||
		dictLookupPath(t, job.ToDict(), "spec", "managedBy") != starlark.String("batch.example.com/custom") ||
		dictLookupPath(t, job.ToDict(), "spec", "scheduling", "schedulingPolicy", "gang", "minCount") != starlark.MakeInt(2) {
		t.Errorf("Job v1.37 fields unexpected: %v", job.ToDict())
	}

	cj := mustKubeResource(t, cronJobSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("nightly")},
		{starlark.String("schedule"), starlark.String("0 2 * * *")},
		{starlark.String("time_zone"), starlark.String("America/New_York")},
		{starlark.String("starting_deadline_seconds"), starlark.MakeInt(120)},
	})
	if dictLookupPath(t, cj.ToDict(), "spec", "timeZone") != starlark.String("America/New_York") {
		t.Errorf("CronJob timeZone unexpected: %v", cj.ToDict())
	}

	hpa := mustKubeResource(t, hpaSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("api-hpa")},
		{starlark.String("scale_target_ref"), makeStarlarkDict("apiVersion", "apps/v1", "kind", "Deployment", "name", "api")},
		{starlark.String("max_replicas"), starlark.MakeInt(10)},
		{starlark.String("behavior"), makeStarlarkDict("scale_down", makeStarlarkDict("stabilization_window_seconds", 60))},
	})
	if dictLookupPath(t, hpa.ToDict(), "spec", "behavior", "scaleDown", "stabilizationWindowSeconds") != starlark.MakeInt(60) {
		t.Errorf("HPA behavior unexpected: %v", hpa.ToDict())
	}

	dc := mustKubeResource(t, deviceClassSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("gpu.example.com")},
		{starlark.String("extended_resource_name"), starlark.String("gpu.example.com/a100")},
	})
	if dictLookupPath(t, dc.ToDict(), "spec", "extendedResourceName") != starlark.String("gpu.example.com/a100") {
		t.Errorf("DeviceClass extendedResourceName unexpected: %v", dc.ToDict())
	}

	rs := mustKubeResource(t, resourceSliceSchema, []starlark.Tuple{
		{starlark.String("name"), starlark.String("slice-1")},
		{starlark.String("driver"), starlark.String("gpu.example.com")},
		{starlark.String("all_nodes"), starlark.True},
		{starlark.String("shared_counters"), starlark.NewList([]starlark.Value{
			makeStarlarkDict("name", "shared", "counters", makeStarlarkDict("mem", makeStarlarkDict("value", "8Gi"))),
		})},
	})
	if dictLookupPath(t, rs.ToDict(), "spec", "allNodes") != starlark.True {
		t.Errorf("ResourceSlice allNodes unexpected: %v", rs.ToDict())
	}
}
