package storage

import "fmt"

// InvalidKeyError reports a key that would escape the backend root.
type InvalidKeyError struct {
	Key string
}

func (e *InvalidKeyError) Error() string {
	return fmt.Sprintf("storage: invalid key %q", e.Key)
}
