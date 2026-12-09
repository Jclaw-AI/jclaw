package registry

import "testing"

func TestStoreImplementationsSatisfyContract(t *testing.T) {
	var _ AppStore = (*Store)(nil)
	var _ AppStore = (*SQLStore)(nil)
}
