package tfstate

import "errors"

// Sentinel errors returned by Parse. Callers check them with errors.Is; the
// returned error may carry additional context via wrapping.
var (
	// ErrNotTerraformState is returned when the input is not a JSON object
	// that looks like Terraform or OpenTofu state (for example it is empty,
	// not JSON, or has no top-level version field).
	ErrNotTerraformState = errors.New("input is not terraform state")

	// ErrUnsupportedVersion is returned when the state format version is not
	// 4. The wrapping error message includes the version that was found.
	ErrUnsupportedVersion = errors.New("unsupported state format version")

	// ErrEncryptedState is returned when the input is OpenTofu encrypted state
	// (a top-level encrypted_data field is present). Decryption is out of
	// scope for this package.
	ErrEncryptedState = errors.New("state is encrypted")
)

// RedactedValue replaces sensitive values in records unless
// Options.IncludeSensitive is set.
const RedactedValue = "<sensitive>"
