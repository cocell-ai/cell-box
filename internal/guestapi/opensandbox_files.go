package guestapi

// OpenSandboxFileRequest is sent to the Guest filesystem worker.
type OpenSandboxFileRequest struct {
	Operation    string                   `json:"operation"`
	Path         string                   `json:"path,omitempty"`
	Paths        []string                 `json:"paths,omitempty"`
	Content      string                   `json:"content,omitempty"`
	Encoding     string                   `json:"encoding,omitempty"`
	RangeHeader  string                   `json:"range_header,omitempty"`
	Mode         *int                     `json:"mode,omitempty"`
	Owner        *string                  `json:"owner,omitempty"`
	Group        *string                  `json:"group,omitempty"`
	Pattern      string                   `json:"pattern,omitempty"`
	Directories  []OpenSandboxDirectory   `json:"directories,omitempty"`
	Moves        []OpenSandboxMove        `json:"moves,omitempty"`
	Replacements []OpenSandboxReplacement `json:"replacements,omitempty"`
}

type OpenSandboxDirectory struct {
	Path  string  `json:"path"`
	Mode  *int    `json:"mode,omitempty"`
	Owner *string `json:"owner,omitempty"`
	Group *string `json:"group,omitempty"`
}

type OpenSandboxMove struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

type OpenSandboxReplacement struct {
	Path       string `json:"path"`
	OldContent string `json:"old_content"`
	NewContent string `json:"new_content"`
}

type OpenSandboxFileInfo struct {
	Path       string `json:"path"`
	Type       string `json:"type"`
	Mode       int    `json:"mode"`
	Owner      string `json:"owner"`
	Group      string `json:"group"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modified_at"`
	CreatedAt  string `json:"created_at"`
}

type OpenSandboxReplaceResult struct {
	Path          string `json:"path"`
	ReplacedCount int    `json:"replaced_count"`
}

type OpenSandboxFileResponse struct {
	Path         string                     `json:"path,omitempty"`
	Content      string                     `json:"content,omitempty"`
	Entries      []OpenSandboxFileInfo      `json:"entries,omitempty"`
	Replacements []OpenSandboxReplaceResult `json:"replacements,omitempty"`
	Error        string                     `json:"error,omitempty"`
	ErrorStatus  int                        `json:"errorStatus,omitempty"`
}
