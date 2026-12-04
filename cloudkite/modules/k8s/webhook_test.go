package k8s

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.starlark.net/starlark"
)

func TestWebhookHandler_ValidateAndSingleMarshalMutation(t *testing.T) {
	mutateCalls := 0
	validateFn := starlark.NewBuiltin("validate", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		obj := args[0].(*AttrDict)
		metaVal, _ := obj.Attr("metadata")
		nameVal, _ := metaVal.(*AttrDict).Attr("name")
		allowed := nameVal.(starlark.String) != "blocked"
		res := starlark.NewDict(2)
		_ = res.SetKey(starlark.String("allowed"), starlark.Bool(allowed))
		if !allowed {
			_ = res.SetKey(starlark.String("message"), starlark.String("name blocked"))
		}
		return res, nil
	})
	mutateFn := starlark.NewBuiltin("mutate", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		mutateCalls++
		m := args[0].(*AttrDict).ToMap()
		meta := m["metadata"].(map[string]any)
		// Mutate map in-place as well as returning modified map to confirm snapshot immutability.
		labels, _ := meta["labels"].(map[string]any)
		if labels == nil {
			labels = make(map[string]any)
			meta["labels"] = labels
		}
		labels["injected"] = "yes"
		return NewAttrDict(m), nil
	})

	wh := &webhookHandler{
		validateFn: validateFn,
		mutateFn:   mutateFn,
		thread:     &starlark.Thread{Name: "webhook-test"},
	}

	// 1. Non-POST rejected.
	reqGet := httptest.NewRequest(http.MethodGet, "/admit", nil)
	recGet := httptest.NewRecorder()
	wh.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", recGet.Code)
	}

	// 2. Rejected by validate -> mutate skipped.
	denyBody := `{"request":{"uid":"u1","object":{"metadata":{"name":"blocked"}}}}`
	recDeny := httptest.NewRecorder()
	wh.ServeHTTP(recDeny, httptest.NewRequest(http.MethodPost, "/admit", strings.NewReader(denyBody)))
	if recDeny.Code != http.StatusOK {
		t.Fatalf("deny status = %d, want 200", recDeny.Code)
	}
	if mutateCalls != 0 {
		t.Fatalf("mutateCalls = %d, want 0 when validation rejects", mutateCalls)
	}

	// 3. Allowed by validate -> mutate produces valid RFC 6902 patch against original snapshot.
	allowBody := `{"request":{"uid":"u2","object":{"metadata":{"name":"web","labels":{"app":"web"}}}}}`
	recAllow := httptest.NewRecorder()
	wh.ServeHTTP(recAllow, httptest.NewRequest(http.MethodPost, "/admit", strings.NewReader(allowBody)))
	if recAllow.Code != http.StatusOK {
		t.Fatalf("allow status = %d, want 200", recAllow.Code)
	}
	if mutateCalls != 1 {
		t.Fatalf("mutateCalls = %d, want 1", mutateCalls)
	}

	var reviewResp struct {
		Response struct {
			UID       string `json:"uid"`
			Allowed   bool   `json:"allowed"`
			PatchType string `json:"patchType"`
			Patch     string `json:"patch"`
		} `json:"response"`
	}
	if err := json.Unmarshal(recAllow.Body.Bytes(), &reviewResp); err != nil {
		t.Fatalf("unmarshal response error: %v", err)
	}
	if !reviewResp.Response.Allowed || reviewResp.Response.UID != "u2" || reviewResp.Response.PatchType != "JSONPatch" {
		t.Fatalf("unexpected response: %+v", reviewResp.Response)
	}
	patchJSON, err := base64.StdEncoding.DecodeString(reviewResp.Response.Patch)
	if err != nil {
		t.Fatalf("decode base64 patch error: %v", err)
	}
	var ops []map[string]any
	if err := json.Unmarshal(patchJSON, &ops); err != nil {
		t.Fatalf("unmarshal JSON patch error: %v", err)
	}
	if len(ops) != 1 || ops[0]["op"] != "add" || ops[0]["path"] != "/metadata/labels/injected" || ops[0]["value"] != "yes" {
		t.Fatalf("unexpected JSONPatch ops: %+v", ops)
	}
}
