package main

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/task"
	"github.com/RinoPaw/Reinor/internal/wire"
)

func TestTaskOutputPages(t *testing.T) {
	want := strings.Repeat("hello 世界\n", 15000)
	r := task.Record{Status: task.Succeeded, Stdout: want}
	var out bytes.Buffer
	offset := 0
	for {
		page, err := readTaskOutput(r, taskOutputArgs{Stream: "stdout", Offset: offset, Limit: 32768})
		if err != nil {
			t.Fatal(err)
		}
		chunk, err := base64.StdEncoding.DecodeString(page.DataBase64)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(chunk)
		if page.EOF {
			break
		}
		if page.NextOffset <= offset {
			t.Fatal("cursor stalled")
		}
		offset = page.NextOffset
	}
	if out.String() != want || len(want) <= 65536 {
		t.Fatal("large retained output could not be reconstructed")
	}
	r.Status = task.Running
	page, err := readTaskOutput(r, taskOutputArgs{Stream: "stdout", Offset: len(want)})
	if err != nil || page.EOF {
		t.Fatal("active stream is not at terminal EOF")
	}
	r.Stdout = strings.Repeat("x", wire.MaxTaskOutput)
	page, err = readTaskOutput(r, taskOutputArgs{Stream: "stdout"})
	if err != nil || !page.MayBeTruncated {
		t.Fatal("missing truncation boundary")
	}
	if _, err := readTaskOutput(r, taskOutputArgs{Stream: "stdout", Offset: -1}); err == nil {
		t.Fatal("negative offset accepted")
	}
}
