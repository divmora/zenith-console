package config

import (
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestTolerations(t *testing.T) {
	const name = "ZENITH_CONSOLE_KUBE_TOLERATIONS"
	m := valid()
	m[name] = `[{"key":"example.com/agents","operator":"Equal","value":"true","effect":"NoSchedule"},
		{"key":"dedicated","value":"agents"}, {"operator":"Exists","effect":"NoExecute","tolerationSeconds":300}]`
	c, err := Load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	secs := int64(300)
	want := []corev1.Toleration{
		{Key: "example.com/agents", Operator: corev1.TolerationOpEqual, Value: "true", Effect: corev1.TaintEffectNoSchedule},
		{Key: "dedicated", Value: "agents"},
		{Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoExecute, TolerationSeconds: &secs},
	}
	if got := c.Sandbox.Kube.Tolerations; !reflect.DeepEqual(got, want) {
		t.Errorf("tolerations = %+v", got)
	}

	for bad, msg := range map[string]string{
		`dedicated=agents:NoSchedule`:                        "not a JSON list",
		`{"operator":"Exists"}`:                              "not a JSON list",
		`[{"operator":"Exists"},{"kye":"a"}]`:                `toleration 2: json: unknown field "kye"`,
		`[null]`:                                             "without a key",
		`[{"value":"a"}]`:                                    "without a key",
		`[{"key":"a b","operator":"Exists"}]`:                `key "a b"`,
		`[{"key":"a","value":"b c"}]`:                        `value "b c"`,
		`[{"key":"a","operator":"Exists","value":"b"}]`:      "takes no value",
		`[{"key":"a","operator":"In"}]`:                      "operator must be",
		`[{"key":"a","operator":"Exists","effect":"Evict"}]`: "effect must be",
		`[{"key":"a","operator":"Exists","effect":"NoSchedule","tolerationSeconds":5}]`: "needs effect NoExecute",
	} {
		m[name] = bad
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), msg) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
