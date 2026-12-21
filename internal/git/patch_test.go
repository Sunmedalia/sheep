package git

import "testing"

func TestParseUnifiedDiffMultiFile(t *testing.T) {
	patch := `diff --git a/foo.go b/foo.go
index 1111111..2222222 100644
--- a/foo.go
+++ b/foo.go
@@ -1,4 +1,5 @@ package main
 package main
 
-func old() {}
+func updated() {}
+func added() {}
 // end
diff --git a/new.txt b/new.txt
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/new.txt
@@ -0,0 +1,2 @@
+hello
+world
\ No newline at end of file
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
--- a/gone.txt
+++ /dev/null
@@ -1,1 +0,0 @@
-bye
diff --git a/old name.txt b/new name.txt
similarity index 100%
rename from old name.txt
rename to new name.txt
diff --git a/img.png b/img.png
Binary files a/img.png and b/img.png differ
`
	files := ParseUnifiedDiff(patch)
	if len(files) != 5 {
		t.Fatalf("expected 5 files, got %d: %+v", len(files), files)
	}

	// File 0: modified
	f0 := files[0]
	if f0.Status != "M" || f0.DisplayPath() != "foo.go" || f0.Additions != 2 || f0.Deletions != 1 || len(f0.Hunks) != 1 {
		t.Fatalf("unexpected file 0: %+v", f0)
	}
	h0 := f0.Hunks[0]
	if h0.OldStart != 1 || h0.NewStart != 1 || len(h0.Lines) != 6 {
		t.Fatalf("unexpected hunk 0: %+v", h0)
	}
	if h0.Lines[2].Kind != PatchLineDel || h0.Lines[2].OldNum != 3 || h0.Lines[2].Text != "func old() {}" {
		t.Fatalf("unexpected del line: %+v", h0.Lines[2])
	}
	if h0.Lines[3].Kind != PatchLineAdd || h0.Lines[3].NewNum != 3 || h0.Lines[3].Text != "func updated() {}" {
		t.Fatalf("unexpected add line: %+v", h0.Lines[3])
	}

	// File 1: added with no-newline marker ignored in line list
	f1 := files[1]
	if f1.Status != "A" || f1.DisplayPath() != "new.txt" || f1.Additions != 2 || len(f1.Hunks) != 1 || len(f1.Hunks[0].Lines) != 2 {
		t.Fatalf("unexpected file 1: %+v", f1)
	}

	// File 2: deleted
	f2 := files[2]
	if f2.Status != "D" || f2.DisplayPath() != "gone.txt" || f2.Deletions != 1 {
		t.Fatalf("unexpected file 2: %+v", f2)
	}

	// File 3: renamed with spaces
	f3 := files[3]
	if f3.Status != "R" || f3.OldPath != "old name.txt" || f3.NewPath != "new name.txt" {
		t.Fatalf("unexpected file 3: %+v", f3)
	}

	// File 4: binary
	f4 := files[4]
	if !f4.Binary || f4.DisplayPath() != "img.png" {
		t.Fatalf("unexpected file 4: %+v", f4)
	}
}

func TestParseUnifiedDiffEmpty(t *testing.T) {
	if got := ParseUnifiedDiff("   \n"); len(got) != 0 {
		t.Fatalf("expected empty result, got %+v", got)
	}
}
