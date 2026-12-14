package gguf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// SafetyFinding describes a suspicious metadata or chat_template pattern found
// inside a GGUF file header.
type SafetyFinding struct {
	Severity string `json:"severity"` // "HIGH" or "WARN"
	Key      string `json:"key"`
	Rule     string `json:"rule"`
	Snippet  string `json:"snippet,omitempty"`
}

// SafetyReport summarizes the static metadata & Jinja chat_template inspection
// of a GGUF v2/v3 file.
type SafetyReport struct {
	Path            string          `json:"path"`
	Version         uint32          `json:"version"`
	TensorCount     uint64          `json:"tensor_count"`
	KVCount         uint64          `json:"kv_count"`
	Architecture    string          `json:"architecture,omitempty"`
	ModelName       string          `json:"model_name,omitempty"`
	Quant           string          `json:"quant,omitempty"`
	HasChatTemplate bool            `json:"has_chat_template"`
	ChatTemplateLen int             `json:"chat_template_len,omitempty"`
	Findings        []SafetyFinding `json:"findings,omitempty"`
}

// Clean reports true when no HIGH-severity exploit patterns were found.
func (r *SafetyReport) Clean() bool {
	if r == nil {
		return false
	}
	for _, f := range r.Findings {
		if f.Severity == "HIGH" {
			return false
		}
	}
	return true
}

// Summary returns a concise 1-line human-readable status string.
func (r *SafetyReport) Summary() string {
	if r == nil {
		return "unknown"
	}
	highCount, warnCount := 0, 0
	for _, f := range r.Findings {
		if f.Severity == "HIGH" {
			highCount++
		} else {
			warnCount++
		}
	}
	arch := r.Architecture
	if arch == "" {
		arch = "unknown"
	}
	tpl := "no chat_template"
	if r.HasChatTemplate {
		tpl = fmt.Sprintf("chat_template inspected (%d B)", r.ChatTemplateLen)
	}
	if highCount > 0 {
		return fmt.Sprintf("ALERT (%d high-risk, %d warn · arch=%s · %s)", highCount, warnCount, arch, tpl)
	}
	if warnCount > 0 {
		return fmt.Sprintf("WARN (%d warning(s) · arch=%s · %s)", warnCount, arch, tpl)
	}
	return fmt.Sprintf("CLEAN (arch=%s · %s · 0 suspicious patterns)", arch, tpl)
}

type safetyRule struct {
	severity string
	needle   string
	label    string
}

var templateSafetyRules = []safetyRule{
	// Jinja2 / Python SSTI & sandbox escape gadgets
	{"HIGH", "__class__", "Python/Jinja SSTI gadget (__class__)"},
	{"HIGH", "__subclasses__", "Python/Jinja SSTI gadget (__subclasses__)"},
	{"HIGH", "__mro__", "Python/Jinja SSTI gadget (__mro__)"},
	{"HIGH", "__builtins__", "Python/Jinja SSTI gadget (__builtins__)"},
	{"HIGH", "__globals__", "Python/Jinja SSTI gadget (__globals__)"},
	{"HIGH", "__import__", "Python/Jinja code execution (__import__)"},
	{"HIGH", "os.popen", "OS command execution (os.popen)"},
	{"HIGH", "os.system", "OS command execution (os.system)"},
	{"HIGH", "subprocess", "OS command execution (subprocess)"},
	{"HIGH", "cycler.__init__", "Jinja2 SSTI gadget (cycler.__init__)"},
	{"HIGH", "lipsum.__globals__", "Jinja2 SSTI gadget (lipsum.__globals__)"},
	{"HIGH", "namespace.__init__", "Jinja2 SSTI gadget (namespace.__init__)"},
	{"HIGH", "eval(", "Dynamic code evaluation (eval)"},
	{"HIGH", "exec(", "Dynamic code execution (exec)"},
	// Shell / download-and-execute indicators inside template metadata
	{"WARN", "curl http", "Network fetch command inside metadata"},
	{"WARN", "wget http", "Network fetch command inside metadata"},
	{"WARN", "powershell ", "PowerShell invocation inside metadata"},
	{"WARN", "/bin/sh", "Shell path inside metadata"},
	{"WARN", "cmd.exe", "Windows shell invocation inside metadata"},
	{"WARN", "base64 -d", "Encoded shell payload pattern inside metadata"},
}

// InspectSafety statically parses a GGUF v2/v3 file's metadata KV pairs in
// milliseconds (skipping tensor data and large token arrays) and scans
// tokenizer.chat_template + metadata strings for SSTI / malicious payloads.
func InspectSafety(path string) (*SafetyReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 64*1024)

	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return nil, err
	}
	if string(magic[:]) != "GGUF" {
		return nil, errors.New("not a GGUF file (missing GGUF magic header)")
	}

	var version uint32
	if err := binary.Read(r, binary.LittleEndian, &version); err != nil {
		return nil, err
	}
	if version < 2 || version > 3 {
		return nil, fmt.Errorf("unsupported GGUF version %d", version)
	}

	var tensorCount, kvCount uint64
	if err := binary.Read(r, binary.LittleEndian, &tensorCount); err != nil {
		return nil, err
	}
	if err := binary.Read(r, binary.LittleEndian, &kvCount); err != nil {
		return nil, err
	}

	rep := &SafetyReport{
		Path:        path,
		Version:     version,
		TensorCount: tensorCount,
		KVCount:     kvCount,
	}

	limit := kvCount
	if limit > maxHeaderKVs {
		limit = maxHeaderKVs
	}

	for i := uint64(0); i < limit; i++ {
		key, err := readGGUFString(r)
		if err != nil {
			return rep, err
		}
		var vtype uint32
		if err := binary.Read(r, binary.LittleEndian, &vtype); err != nil {
			return rep, err
		}

		switch {
		case key == "general.file_type" && (vtype == ggufTypeUint32 || vtype == ggufTypeInt32):
			if vtype == ggufTypeUint32 {
				var ft uint32
				if err := binary.Read(r, binary.LittleEndian, &ft); err != nil {
					return rep, err
				}
				rep.Quant = llamaFileTypeNames[ft]
			} else {
				var ft int32
				if err := binary.Read(r, binary.LittleEndian, &ft); err != nil {
					return rep, err
				}
				if ft >= 0 {
					rep.Quant = llamaFileTypeNames[uint32(ft)]
				}
			}

		case vtype == ggufTypeString && shouldInspectMetadataKey(key):
			val, err := readGGUFString(r)
			if err != nil {
				return rep, err
			}
			switch key {
			case "general.architecture":
				rep.Architecture = val
			case "general.name":
				rep.ModelName = val
			}
			if key == "tokenizer.chat_template" || strings.HasPrefix(key, "tokenizer.chat_template.") {
				rep.HasChatTemplate = true
				if len(val) > rep.ChatTemplateLen {
					rep.ChatTemplateLen = len(val)
				}
				if len(val) > 64*1024 {
					rep.Findings = append(rep.Findings, SafetyFinding{
						Severity: "WARN",
						Key:      key,
						Rule:     fmt.Sprintf("Unusually large chat_template (%d bytes)", len(val)),
					})
				}
			}
			rep.Findings = append(rep.Findings, scanMetadataValue(key, val)...)

		default:
			if err := skipGGUFValue(r, vtype, 0); err != nil {
				return rep, err
			}
		}
	}

	return rep, nil
}

func shouldInspectMetadataKey(key string) bool {
	if key == "tokenizer.chat_template" || strings.HasPrefix(key, "tokenizer.chat_template.") {
		return true
	}
	if strings.HasPrefix(key, "general.") {
		return true
	}
	return false
}

func scanMetadataValue(key, val string) []SafetyFinding {
	low := strings.ToLower(val)
	var out []SafetyFinding
	for _, rule := range templateSafetyRules {
		if idx := strings.Index(low, rule.needle); idx >= 0 {
			start := idx - 20
			if start < 0 {
				start = 0
			}
			end := idx + len(rule.needle) + 20
			if end > len(val) {
				end = len(val)
			}
			snippet := strings.ReplaceAll(strings.TrimSpace(val[start:end]), "\n", " ")
			out = append(out, SafetyFinding{
				Severity: rule.severity,
				Key:      key,
				Rule:     rule.label,
				Snippet:  snippet,
			})
		}
	}
	return out
}
