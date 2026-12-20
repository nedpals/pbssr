package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type streamSemantics struct {
	Chunked               bool    `json:"chunked"`
	Chunks                int     `json:"chunks"`
	FirstChunkBytes       int     `json:"first_chunk_bytes"`
	FirstChunkMS          float64 `json:"first_chunk_ms"`
	TotalMS               float64 `json:"total_ms"`
	FirstChunkHasFallback bool    `json:"first_chunk_has_fallback"`
	BodyBytes             int     `json:"body_bytes"`
}

func fetchChunkedBody(target string) ([]byte, streamSemantics, error) {
	parsed, err := url.Parse(target)
	if err != nil {
		return nil, streamSemantics{}, fmt.Errorf("parse target: %w", err)
	}
	conn, err := net.DialTimeout("tcp", parsed.Host, 5*time.Second)
	if err != nil {
		return nil, streamSemantics{}, fmt.Errorf("dial %s: %w", parsed.Host, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\nUser-Agent: pbssr-matched-bench\r\n\r\n", parsed.RequestURI(), parsed.Host); err != nil {
		return nil, streamSemantics{}, fmt.Errorf("write request: %w", err)
	}
	reader := bufio.NewReader(conn)
	start := time.Now()
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		return nil, streamSemantics{}, fmt.Errorf("read status: %w", err)
	}
	statusFields := strings.Fields(statusLine)
	if len(statusFields) < 2 || statusFields[1] != "200" {
		return nil, streamSemantics{}, fmt.Errorf("unexpected status line %q", strings.TrimSpace(statusLine))
	}
	headers := make(map[string]string)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, streamSemantics{}, fmt.Errorf("read headers: %w", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		headers[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	chunked := strings.Contains(strings.ToLower(headers["transfer-encoding"]), "chunked")
	if !chunked || headers["content-length"] != "" {
		return nil, streamSemantics{}, fmt.Errorf("stream response is not chunked without Content-Length (transfer-encoding=%q content-length=%q)",
			headers["transfer-encoding"], headers["content-length"])
	}
	var full bytes.Buffer
	semantics := streamSemantics{Chunked: true}
	var firstChunk time.Time
	for {
		sizeLine, err := reader.ReadString('\n')
		if err != nil {
			return nil, streamSemantics{}, fmt.Errorf("read chunk size: %w", err)
		}
		sizeText := strings.TrimSpace(sizeLine)
		if idx := strings.IndexByte(sizeText, ';'); idx >= 0 {
			sizeText = sizeText[:idx]
		}
		size, err := strconv.ParseInt(sizeText, 16, 64)
		if err != nil || size < 0 {
			return nil, streamSemantics{}, fmt.Errorf("invalid chunk size %q", sizeText)
		}
		if size == 0 {
			for {
				trailer, err := reader.ReadString('\n')
				if err != nil {
					return nil, streamSemantics{}, fmt.Errorf("read trailers: %w", err)
				}
				if strings.TrimRight(trailer, "\r\n") == "" {
					break
				}
			}
			break
		}
		if size > 64<<20 {
			return nil, streamSemantics{}, fmt.Errorf("chunk too large: %d", size)
		}
		chunk := make([]byte, size)
		if _, err := io.ReadFull(reader, chunk); err != nil {
			return nil, streamSemantics{}, fmt.Errorf("read chunk body: %w", err)
		}
		if _, err := io.ReadFull(reader, make([]byte, 2)); err != nil {
			return nil, streamSemantics{}, fmt.Errorf("read chunk terminator: %w", err)
		}
		if semantics.Chunks == 0 {
			firstChunk = time.Now()
			semantics.FirstChunkBytes = len(chunk)
			semantics.FirstChunkHasFallback = bytes.Contains(chunk, []byte("Loading items..."))
		}
		semantics.Chunks++
		full.Write(chunk)
	}
	end := time.Now()
	semantics.BodyBytes = full.Len()
	semantics.TotalMS = round3(float64(end.Sub(start).Nanoseconds()) / 1e6)
	if !firstChunk.IsZero() {
		semantics.FirstChunkMS = round3(float64(firstChunk.Sub(start).Nanoseconds()) / 1e6)
	}
	return full.Bytes(), semantics, nil
}
