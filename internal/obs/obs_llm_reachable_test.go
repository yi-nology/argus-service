package obs

import "testing"

func TestSetLLMReachable(t *testing.T) {
	SetLLMReachable(true)
	SetLLMReachable(false)
}
