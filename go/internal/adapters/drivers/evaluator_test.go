package drivers

import "testing"

func TestEveryDriverDecidesOnAnEvaluator(t *testing.T) {
	for _, name := range NativeExecutables() {
		if NativeDriverEvaluator(name) == EvaluatorUndecided {
			t.Errorf("%s neither has an evaluator nor states that it has none", name)
		}
	}
}
