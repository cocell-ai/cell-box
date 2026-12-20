package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/cocell-ai/cell-box/internal/guestapi"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"
)

const openSandboxFileLimit = 1 << 20
const openSandboxFileEntriesLimit = 1000

// The worker runs with the same UID and GID as a command in the Box. This
// ensures that file operations cannot use the supervisor's root privileges.
func (s *Server) registerOpenSandboxFileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/opensandbox/files", s.openSandboxFileHandler)
}

func (s *Server) openSandboxFileHandler(w http.ResponseWriter, r *http.Request) {
	s.beginCommand()
	defer s.endCommand()
	var request guestapi.OpenSandboxFileRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	data, err := json.Marshal(request)
	if err != nil {
		http.Error(w, "invalid file operation", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cmd := prepareCommand(ctx, s.self, s.cfg.Agent, nil,
		[]string{s.self, "__opensandbox_file_worker"}, s.cfg.Workspace, "/home/agent", nil, 0)
	cmd.Stdin = bytes.NewReader(data)
	var output boundedBuffer
	var stderr boundedBuffer
	cmd.Stdout, cmd.Stderr = &output, &stderr
	if err := cmd.Run(); err != nil {
		http.Error(w, "filesystem worker failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if output.truncated {
		http.Error(w, "filesystem response exceeds limit", http.StatusRequestEntityTooLarge)
		return
	}
	var response guestapi.OpenSandboxFileResponse
	if err := json.Unmarshal(output.b, &response); err != nil {
		http.Error(w, "invalid filesystem worker response", http.StatusBadGateway)
		return
	}
	if response.Error != "" {
		http.Error(w, response.Error, response.ErrorStatus)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// RunOpenSandboxFileWorker handles one request as the sandbox Agent.
func RunOpenSandboxFileWorker(input io.Reader, output io.Writer) error {
	var req guestapi.OpenSandboxFileRequest
	dec := json.NewDecoder(io.LimitReader(input, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return err
	}
	response, err := openSandboxFiles(req)
	if err != nil {
		response.Error = err.Error()
		response.ErrorStatus = http.StatusBadRequest
		switch {
		case errors.Is(err, os.ErrNotExist):
			response.ErrorStatus = http.StatusNotFound
			response.Error = "File or directory not found: " + response.Error
		case errors.Is(err, os.ErrPermission):
			response.ErrorStatus = http.StatusForbidden
		}
	}
	return json.NewEncoder(output).Encode(response)
}

func openSandboxPath(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) || len(name) > 4096 {
		return "", errors.New("invalid filesystem path")
	}
	return filepath.Abs(name)
}

func openSandboxMode(mode *int) (os.FileMode, error) {
	value := 755
	if mode != nil {
		value = *mode
	}
	parsed, err := strconv.ParseUint(strconv.Itoa(value), 8, 12)
	if err != nil || parsed > 0777 {
		return 0, errors.New("mode must be octal permission digits, such as 755")
	}
	return os.FileMode(parsed), nil
}

func openSandboxOwnership(path string, owner, group *string) error {
	uid, gid := -1, -1
	if owner != nil {
		value, err := strconv.Atoi(*owner)
		if err != nil {
			info, lookupErr := user.Lookup(*owner)
			if lookupErr != nil {
				return fmt.Errorf("unknown owner %q", *owner)
			}
			value, err = strconv.Atoi(info.Uid)
		}
		if err != nil || value < 0 {
			return errors.New("invalid owner")
		}
		uid = value
	}
	if group != nil {
		value, err := strconv.Atoi(*group)
		if err != nil {
			info, lookupErr := user.LookupGroup(*group)
			if lookupErr != nil {
				return fmt.Errorf("unknown group %q", *group)
			}
			value, err = strconv.Atoi(info.Gid)
		}
		if err != nil || value < 0 {
			return errors.New("invalid group")
		}
		gid = value
	}
	if uid == -1 && gid == -1 {
		return nil
	}
	return os.Chown(path, uid, gid)
}

func openSandboxEncoding(name string, data []byte, encode bool) ([]byte, error) {
	switch strings.ToLower(name) {
	case "", "utf-8", "utf8":
		if !utf8.Valid(data) {
			return nil, errors.New("content is not valid UTF-8")
		}
		return data, nil
	case "ascii", "us-ascii":
		for _, char := range data {
			if char > 127 {
				return nil, errors.New("content is not valid ASCII")
			}
		}
		return data, nil
	}
	encoding, err := htmlindex.Get(name)
	switch strings.ToLower(name) {
	case "latin-1", "latin1", "iso-8859-1", "iso8859-1", "iso8859_1":
		encoding = charmap.ISO8859_1
		err = nil
	}
	if err != nil {
		return nil, fmt.Errorf("unsupported encoding %q", name)
	}
	var transformer transform.Transformer = encoding.NewDecoder()
	if encode {
		transformer = encoding.NewEncoder()
	}
	result, _, err := transform.Bytes(transformer, data)
	return result, err
}

func openSandboxRead(name, encoding, rangeHeader string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("path is not a regular file")
	}
	start, end := int64(0), info.Size()
	if rangeHeader != "" {
		spec, ok := strings.CutPrefix(rangeHeader, "bytes=")
		if !ok || strings.Contains(spec, ",") {
			return "", errors.New("invalid byte range")
		}
		first, last, ok := strings.Cut(spec, "-")
		if !ok {
			return "", errors.New("invalid byte range")
		}
		if first == "" {
			suffix, parseErr := strconv.ParseInt(last, 10, 64)
			if parseErr != nil || suffix <= 0 {
				return "", errors.New("invalid byte range")
			}
			start = max(0, end-suffix)
		} else {
			start, err = strconv.ParseInt(first, 10, 64)
			if err != nil || start < 0 || start >= end {
				return "", errors.New("invalid byte range")
			}
			if last != "" {
				lastByte, parseErr := strconv.ParseInt(last, 10, 64)
				if parseErr != nil || lastByte < start {
					return "", errors.New("invalid byte range")
				}
				if lastByte < end-1 {
					end = lastByte + 1
				}
			}
		}
	}
	if end-start > openSandboxFileLimit {
		return "", errors.New("file exceeds response limit; use range_header")
	}
	data, err := io.ReadAll(io.NewSectionReader(f, start, end-start))
	if err != nil {
		return "", err
	}
	data, err = openSandboxEncoding(encoding, data, false)
	return string(data), err
}

func openSandboxMatch(pattern, relative, base string) (bool, error) {
	if !strings.Contains(pattern, "/") {
		if pattern == "**" {
			return true, nil
		}
		return filepath.Match(pattern, base)
	}
	patternParts := strings.Split(pattern, "/")
	pathParts := strings.Split(relative, "/")
	if len(patternParts) > 64 || len(pathParts) > 128 {
		return false, errors.New("glob pattern or search path is too deep")
	}
	type state struct{ pattern, path int }
	cache := make(map[state]bool)
	seen := make(map[state]bool)
	var match func(int, int) (bool, error)
	match = func(i, j int) (bool, error) {
		key := state{i, j}
		if seen[key] {
			return cache[key], nil
		}
		seen[key] = true
		if i == len(patternParts) {
			cache[key] = j == len(pathParts)
			return cache[key], nil
		}
		if patternParts[i] == "**" {
			ok, err := match(i+1, j)
			if err != nil || ok {
				cache[key] = ok
				return ok, err
			}
			if j < len(pathParts) {
				ok, err = match(i, j+1)
				cache[key] = ok
				return ok, err
			}
			return false, nil
		}
		if j == len(pathParts) {
			return false, nil
		}
		ok, err := filepath.Match(patternParts[i], pathParts[j])
		if err != nil || !ok {
			return false, err
		}
		ok, err = match(i+1, j+1)
		cache[key] = ok
		return ok, err
	}
	return match(0, 0)
}

func openSandboxFiles(req guestapi.OpenSandboxFileRequest) (guestapi.OpenSandboxFileResponse, error) {
	response := guestapi.OpenSandboxFileResponse{}
	switch req.Operation {
	case "read":
		name, err := openSandboxPath(req.Path)
		if err != nil {
			return response, err
		}
		response.Path = req.Path
		response.Content, err = openSandboxRead(name, req.Encoding, req.RangeHeader)
		return response, err
	case "write":
		name, err := openSandboxPath(req.Path)
		if err != nil {
			return response, err
		}
		mode, err := openSandboxMode(req.Mode)
		if err != nil {
			return response, err
		}
		data, err := openSandboxEncoding(req.Encoding, []byte(req.Content), true)
		if err != nil {
			return response, err
		}
		if len(data) > openSandboxFileLimit {
			return response, errors.New("file exceeds write limit")
		}
		if err := os.WriteFile(name, data, mode); err != nil {
			return response, err
		}
		if err := openSandboxOwnership(name, req.Owner, req.Group); err != nil {
			return response, err
		}
		return response, os.Chmod(name, mode)
	case "delete", "delete_directories":
		if len(req.Paths) > openSandboxFileEntriesLimit {
			return response, errors.New("too many paths")
		}
		for _, path := range req.Paths {
			name, err := openSandboxPath(path)
			if err != nil {
				return response, err
			}
			info, err := os.Lstat(name)
			if err != nil {
				return response, err
			}
			if req.Operation == "delete" {
				if info.IsDir() {
					return response, errors.New("path is a directory")
				}
				err = os.Remove(name)
			} else {
				if !info.IsDir() {
					return response, errors.New("path is not a directory")
				}
				err = os.RemoveAll(name)
			}
			if err != nil {
				return response, err
			}
		}
		return response, nil
	case "create_directories":
		if len(req.Directories) > openSandboxFileEntriesLimit {
			return response, errors.New("too many directories")
		}
		for _, entry := range req.Directories {
			name, err := openSandboxPath(entry.Path)
			if err != nil {
				return response, err
			}
			mode, err := openSandboxMode(entry.Mode)
			if err != nil {
				return response, err
			}
			if err := os.MkdirAll(name, mode); err != nil {
				return response, err
			}
			if err := openSandboxOwnership(name, entry.Owner, entry.Group); err != nil {
				return response, err
			}
			if err := os.Chmod(name, mode); err != nil {
				return response, err
			}
		}
		return response, nil
	case "move":
		if len(req.Moves) > openSandboxFileEntriesLimit {
			return response, errors.New("too many move entries")
		}
		for _, entry := range req.Moves {
			source, err := openSandboxPath(entry.Source)
			if err != nil {
				return response, err
			}
			dest, err := openSandboxPath(entry.Destination)
			if err != nil {
				return response, err
			}
			if err := os.Rename(source, dest); err != nil {
				return response, err
			}
		}
		return response, nil
	case "replace":
		if len(req.Replacements) > openSandboxFileEntriesLimit {
			return response, errors.New("too many replacement entries")
		}
		response.Replacements = make([]guestapi.OpenSandboxReplaceResult, 0, len(req.Replacements))
		for _, entry := range req.Replacements {
			name, err := openSandboxPath(entry.Path)
			if err != nil {
				return response, err
			}
			if entry.OldContent == "" {
				return response, errors.New("old_content must not be empty")
			}
			file, err := os.Open(name)
			if err != nil {
				return response, err
			}
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				file.Close()
				if err != nil {
					return response, err
				}
				return response, errors.New("path is not a regular file")
			}
			data, readErr := io.ReadAll(io.LimitReader(file, openSandboxFileLimit+1))
			closeErr := file.Close()
			if readErr != nil {
				return response, readErr
			}
			if closeErr != nil {
				return response, closeErr
			}
			if len(data) > openSandboxFileLimit {
				return response, errors.New("file exceeds replacement limit")
			}
			count := bytes.Count(data, []byte(entry.OldContent))
			updated := bytes.ReplaceAll(data, []byte(entry.OldContent), []byte(entry.NewContent))
			if len(updated) > openSandboxFileLimit {
				return response, errors.New("replacement exceeds file limit")
			}
			if err := os.WriteFile(name, updated, 0); err != nil {
				return response, err
			}
			response.Replacements = append(response.Replacements, guestapi.OpenSandboxReplaceResult{Path: entry.Path, ReplacedCount: count})
		}
		return response, nil
	case "search":
		name, err := openSandboxPath(req.Path)
		if err != nil {
			return response, err
		}
		if req.Pattern == "" {
			return response, errors.New("pattern must not be empty")
		}
		if _, err := filepath.Match(req.Pattern, ""); err != nil {
			return response, err
		}
		response.Entries = []guestapi.OpenSandboxFileInfo{}
		owners := map[string]string{}
		groups := map[string]string{}
		visited := 0
		err = filepath.WalkDir(name, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			visited++
			if visited > 100000 {
				return errors.New("search traversal limit exceeded")
			}
			if path == name {
				return nil
			}
			relative, err := filepath.Rel(name, path)
			if err != nil {
				return err
			}
			matches, err := openSandboxMatch(req.Pattern, relative, entry.Name())
			if err != nil || !matches {
				return err
			}
			if len(response.Entries) >= openSandboxFileEntriesLimit {
				return errors.New("too many matching entries")
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			result := guestapi.OpenSandboxFileInfo{Path: path, Size: info.Size(), ModifiedAt: info.ModTime().UTC().Format(time.RFC3339Nano), CreatedAt: info.ModTime().UTC().Format(time.RFC3339Nano)}
			result.Mode, _ = strconv.Atoi(strconv.FormatUint(uint64(info.Mode().Perm()), 8))
			switch {
			case info.IsDir():
				result.Type, result.Size = "directory", 0
			case info.Mode().IsRegular():
				result.Type = "file"
			case info.Mode()&os.ModeSymlink != 0:
				result.Type = "symlink"
			default:
				result.Type = "other"
			}
			if stat, ok := info.Sys().(*syscall.Stat_t); ok {
				uid := strconv.FormatUint(uint64(stat.Uid), 10)
				gid := strconv.FormatUint(uint64(stat.Gid), 10)
				owner, found := owners[uid]
				if !found {
					owner = uid
					if account, err := user.LookupId(uid); err == nil {
						owner = account.Username
					}
					owners[uid] = owner
				}
				group, found := groups[gid]
				if !found {
					group = gid
					if account, err := user.LookupGroupId(gid); err == nil {
						group = account.Name
					}
					groups[gid] = group
				}
				result.Owner, result.Group = owner, group
				result.CreatedAt = time.Unix(stat.Ctim.Sec, stat.Ctim.Nsec).UTC().Format(time.RFC3339Nano)
			}
			response.Entries = append(response.Entries, result)
			return nil
		})
		return response, err
	default:
		return response, errors.New("unknown file operation")
	}
}
