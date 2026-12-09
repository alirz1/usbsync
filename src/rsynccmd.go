package main

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// This file builds the plain rsync commands a saved job would run, so they
// can be copied and run by hand on the NAS. It mirrors the argument building
// in execute() (runner.go); keep the two in step when the sync options change.

// shellQuote quotes one argument for a POSIX shell.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[]{}()<>|&;#~=") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// formatCommand renders args as one shell command line.
func formatCommand(args []string) string {
	parts := []string{"rsync"}
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

// manualRsync returns the rsync commands for a saved job, as text.
func manualRsync(j Job) (string, error) {
	normalizeOptions(&j.Options)
	drive, pairs, err := resolveAll(&j)
	if err != nil {
		return "", err
	}
	o := j.Options

	rsyncBin := "rsync"
	if _, err := exec.LookPath("rsync"); err != nil {
		for _, c := range []string{"/usr/bin/rsync", "/bin/rsync"} {
			if _, e := os.Stat(c); e == nil {
				rsyncBin = c
			}
		}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "# USB Sync job %q. Run these on the NAS (for example over SSH), one after another.\n", j.Name)
	fmt.Fprintf(&out, "# Drive: %s (%s) mounted at %s\n", drive.Name, drive.FSType, drive.Mount)
	fmt.Fprintf(&out, "# Criteria: %s\n", criteriaText(o, drive.FSType))

	// Same adjustments execute() makes when the destination can't keep file dates.
	timesOK := canSetTimes(pairs[0].dest, drive.Mount)
	if !timesOK {
		out.WriteString("# This drive can't keep file dates, so dates aren't preserved and files are compared by the same rules USB Sync uses.\n")
		switch compareMode(o) {
		case "quick":
			o.Compare = "size"
		}
		o.Update = false
		o.ModifyWindow = nil
	}
	timesFlag := "-rt"
	if !timesOK {
		timesFlag = "-r"
	}

	base := []string{timesFlag, "--out-format=%i %l %n", "--info=progress2", "--stats"}
	if compareMode(o) == "checksum" {
		base = append(base, "--no-inc-recursive")
	}
	if rsyncAtLeast(rsyncBin, 3, 1) {
		base = append(base, "--outbuf=N")
	}
	base = append(base, "--partial-dir="+partialDirName)
	if isPosixFS(drive.FSType) {
		base = append(base, "-l", "-p")
	}
	base = append(base, criteriaArgs(o, drive.FSType)...)
	if o.Delete {
		base = append(base, "--delete")
	}
	if o.Delete && o.DeleteExcluded {
		base = append(base, "--delete-excluded")
	}
	if o.SkipSystem {
		base = append(base, "--filter=-p @eaDir", "--filter=-p #recycle", "--filter=-p #snapshot", "--filter=-p .SynologyWorkingDirectory")
	}
	for _, e := range o.Excludes {
		base = append(base, "--filter=-p "+e)
	}

	commandsDir := filepath.Join(dataDir, "commands")
	for pi, pp := range pairs {
		if len(pairs) > 1 {
			fmt.Fprintf(&out, "\n# Pair %d: %s → %s\n", pi+1, strings.Join(pp.srcs, ", "), pp.dest)
		} else {
			fmt.Fprintf(&out, "\n# %s → %s\n", strings.Join(pp.srcs, ", "), pp.dest)
		}

		args := append([]string{}, base...)
		for _, sp := range skipPatterns(pp.pj, pp.srcs, drive) {
			args = append(args, "--exclude="+sp.pattern)
		}
		if o.Delete {
			if bad, _ := unreadableDirs(pp, drive, o.SkipSystem); len(bad) > 0 {
				root := func(src string) string {
					if pp.pj.CopyMode == "contents" {
						return src
					}
					return filepath.Dir(src)
				}
				for _, d := range bad {
					for _, src := range pp.srcs {
						if underOrEqual(d, src) && d != src {
							rel, _ := filepath.Rel(root(src), d)
							rel = filepath.ToSlash(rel)
							args = append(args, "--exclude=/"+rsyncLiteral(rel))
							if o.DeleteExcluded {
								args = append(args, "--filter=P /"+rsyncLiteral(rel), "--filter=P /"+rsyncLiteral(rel)+"/***")
							}
							break
						}
					}
				}
			}
		}

		// Date filter: planPasses writes a file list at run time. Here the list
		// is written now and kept in the commands folder, so the command can use it.
		tmpRun := &Run{ID: "cmd-" + randHex(4)}
		passes, err := planPasses(tmpRun, pp.pj, pp.srcs, pi*16, func(string, ...any) {})
		if err != nil {
			return "", fmt.Errorf("Could not prepare the date filter: %v", err)
		}
		if err := os.MkdirAll(commandsDir, 0o755); err != nil {
			return "", err
		}
		for i := range passes {
			if passes[i].listFile == "" {
				continue
			}
			name := fmt.Sprintf("%s-pair%d-pass%d.list", j.ID, pi+1, i+1)
			dst := filepath.Join(commandsDir, name)
			if err := os.Rename(passes[i].listFile, dst); err != nil {
				return "", err
			}
			passes[i].listFile = dst
		}
		if len(passes) > 0 && passes[0].listFile != "" {
			out.WriteString("# Date filter: the file list below was made when this text was generated.\n")
		}

		for i, p := range passes {
			if p.listFile != "" && p.count == 0 {
				fmt.Fprintf(&out, "# Part %d: no files match the date filter, nothing to run.\n", i+1)
				continue
			}
			cmd := append([]string{}, args...)
			if p.listFile != "" {
				cmd = append(cmd, "--from0", "--files-from="+p.listFile)
			}
			cmd = append(cmd, p.srcs...)
			cmd = append(cmd, strings.TrimSuffix(pp.dest, "/")+"/")
			if len(passes) > 1 {
				fmt.Fprintf(&out, "# Part %d of %d\n", i+1, len(passes))
			}
			out.WriteString(formatCommand(cmd))
			out.WriteString("\n")
		}
	}
	return out.String(), nil
}

// handleRsyncCommands returns the rsync commands a saved job would run.
func handleRsyncCommands(w http.ResponseWriter, r *http.Request) {
	j, ok := findJob(r.PathValue("id"))
	if !ok {
		errJSON(w, 404, "job not found")
		return
	}
	text, err := manualRsync(j)
	if err != nil {
		errJSON(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"commands": text})
}
