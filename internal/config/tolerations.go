package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/validate/content"
)

// tolerations reads a JSON list of Kubernetes tolerations, as in a pod spec.
// It checks what the API server would, so a mistake stops the console at
// start rather than every task when its pod is created.
func tolerations(s string) ([]corev1.Toleration, error) {
	// Decoded one by one to say which is wrong, and strictly: a misspelt
	// "key" would otherwise tolerate every taint.
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, fmt.Errorf("not a JSON list of tolerations: %w", err)
	}
	var out []corev1.Toleration
	var errs []error
	for i, r := range raw {
		var t corev1.Toleration
		dec := json.NewDecoder(strings.NewReader(string(r)))
		dec.DisallowUnknownFields()
		err := dec.Decode(&t)
		if err == nil {
			err = checkToleration(t)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("toleration %d: %w", i+1, err))
			continue
		}
		out = append(out, t)
	}
	return out, errors.Join(errs...)
}

func checkToleration(t corev1.Toleration) error {
	if t.Key != "" {
		if msgs := content.IsLabelKey(t.Key); len(msgs) > 0 {
			return fmt.Errorf("key %q: %s", t.Key, strings.Join(msgs, "; "))
		}
	}
	switch t.Operator {
	case corev1.TolerationOpExists:
		if t.Value != "" {
			return errors.New("operator Exists takes no value")
		}
	case "", corev1.TolerationOpEqual:
		if t.Key == "" {
			return errors.New("a toleration without a key needs operator Exists")
		}
		if msgs := content.IsLabelValue(t.Value); len(msgs) > 0 {
			return fmt.Errorf("value %q: %s", t.Value, strings.Join(msgs, "; "))
		}
	default:
		return fmt.Errorf("operator must be Exists or Equal, got %q", t.Operator)
	}
	switch t.Effect {
	case "", corev1.TaintEffectNoSchedule, corev1.TaintEffectPreferNoSchedule, corev1.TaintEffectNoExecute:
	default:
		return fmt.Errorf("effect must be NoSchedule, PreferNoSchedule or NoExecute, got %q", t.Effect)
	}
	if t.TolerationSeconds != nil && t.Effect != corev1.TaintEffectNoExecute {
		return errors.New("tolerationSeconds needs effect NoExecute")
	}
	return nil
}
