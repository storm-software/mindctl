package contextmode

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/storm-software/mindctl/internal/storage"
)

const (
	maxChunkBytes = 2048
	// minChunkBytes stops a source made of headings from becoming one row per line.
	minChunkBytes = 256
	maxQueries    = 16
	maxQueryBytes = 1024
	// runesPerToken matches the executor's token estimate.
	runesPerToken = 4
)

// split cuts text at Markdown headings and line boundaries into chunks that
// concatenate to text. Lines longer than a chunk are cut between runes.
func split(text string) []storage.ContextChunk {
	var chunks []storage.ContextChunk
	start, startLine := 0, 1
	emit := func(end, endLine int) {
		chunks = append(chunks, storage.ContextChunk{StartLine: startLine, EndLine: endLine, Text: text[start:end]})
		start = end
	}
	line := 1
	for pos := 0; pos < len(text); line++ {
		next := len(text)
		if i := strings.IndexByte(text[pos:], '\n'); i >= 0 {
			next = pos + i + 1
		}
		if pos > start && (next-start > maxChunkBytes || pos-start >= minChunkBytes && isHeading(text[pos:next])) {
			emit(pos, line-1)
			startLine = line
		}
		for next-start > maxChunkBytes {
			cut := start + maxChunkBytes
			for !utf8.RuneStart(text[cut]) {
				cut--
			}
			emit(cut, line)
		}
		pos = next
	}
	if start < len(text) {
		emit(len(text), line-1)
	}
	return chunks
}

func isHeading(line string) bool {
	level := len(line) - len(strings.TrimLeft(line, "#"))
	return level >= 1 && level <= 6 && strings.HasPrefix(line[level:], " ")
}

// Search returns one page of ranked or exact snippets. The search token limit
// covers all queries together. Snippets are untrusted tool output.
func (s *Store) Search(ctx context.Context, scope Scope, query Query) (Page, error) {
	if err := validScope(scope); err != nil {
		return Page{}, err
	}
	if err := query.validate(); err != nil {
		return Page{}, err
	}
	// ponytail: each search decrypts and indexes its sources again, at most
	// max_session_bytes. That leaves no plaintext index to purge; cache one per
	// session if searches of full sessions prove slow.
	sources, err := s.db.ReadContextSources(ctx, scope, query.Handle, s.now())
	if err != nil {
		return Page{}, err
	}
	var results []Snippet
	if len(query.Queries) == 0 {
		results = readLines(sources, query.StartLine, query.EndLine)
	} else {
		results = rank(sources, query.Queries)
	}
	return paginate(results, query, sources, int(s.policy.Load().limits.SearchTokens)*runesPerToken)
}

func (q Query) validate() error {
	if len(q.Queries) == 0 {
		if q.Handle == "" || q.StartLine < 0 || q.EndLine < 0 || q.EndLine > 0 && q.EndLine < q.StartLine {
			return ErrInvalid
		}
		return nil
	}
	if len(q.Queries) > maxQueries || q.StartLine != 0 || q.EndLine != 0 {
		return ErrInvalid
	}
	for _, text := range q.Queries {
		if strings.TrimSpace(text) == "" || len(text) > maxQueryBytes {
			return ErrInvalid
		}
	}
	return nil
}

// readLines returns lines from through to of the sources; zero to is the end.
func readLines(sources []storage.StoredContextSource, from, to int) []Snippet {
	from = max(from, 1)
	if to == 0 {
		to = math.MaxInt
	}
	var results []Snippet
	for _, source := range sources {
		for _, chunk := range source.Chunks {
			if chunk.EndLine < from || chunk.StartLine > to {
				continue
			}
			first, last := max(from, chunk.StartLine), min(to, chunk.EndLine)
			lines := strings.SplitAfter(chunk.Text, "\n")
			end := min(last-chunk.StartLine+1, len(lines))
			text := strings.Join(lines[first-chunk.StartLine:end], "")
			results = append(results, Snippet{Handle: source.Handle, StartLine: first, EndLine: last, Text: text})
		}
	}
	return results
}

// words splits lowercase text into terms, keeping snake_case identifiers whole.
func words(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return r != '_' && !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

// rank orders matching chunks for each query by BM25, with chunks containing
// the query verbatim (ignoring case) first, then interleaves the queries so
// each contributes to the first page.
func rank(sources []storage.StoredContextSource, queries []string) []Snippet {
	type document struct {
		snippet Snippet
		lower   string
		counts  map[string]int
		length  float64
	}
	wanted := map[string]bool{}
	for _, query := range queries {
		for _, term := range words(strings.ToLower(query)) {
			wanted[term] = true
		}
	}
	var documents []document
	frequency := map[string]float64{}
	var total float64
	for _, source := range sources {
		for _, chunk := range source.Chunks {
			doc := document{
				snippet: Snippet{Handle: source.Handle, StartLine: chunk.StartLine, EndLine: chunk.EndLine, Text: chunk.Text},
				lower:   strings.ToLower(chunk.Text), counts: map[string]int{},
			}
			for _, term := range words(doc.lower) {
				doc.length++
				if wanted[term] {
					doc.counts[term]++
				}
			}
			for term := range doc.counts {
				frequency[term]++
			}
			total += doc.length
			documents = append(documents, doc)
		}
	}
	average := max(total/float64(max(len(documents), 1)), 1)

	type match struct {
		index   int
		literal bool
		score   float64
	}
	ranked := make([][]match, len(queries))
	longest := 0
	for i, query := range queries {
		literal := strings.ToLower(strings.TrimSpace(query))
		terms := words(literal)
		slices.Sort(terms)
		terms = slices.Compact(terms)
		for index, doc := range documents {
			m := match{index: index, literal: strings.Contains(doc.lower, literal)}
			for _, term := range terms {
				if count := float64(doc.counts[term]); count > 0 {
					idf := math.Log(1 + (float64(len(documents))-frequency[term]+0.5)/(frequency[term]+0.5))
					m.score += idf * count * 2.2 / (count + 1.2*(0.25+0.75*doc.length/average))
				}
			}
			if m.literal || m.score > 0 {
				ranked[i] = append(ranked[i], m)
			}
		}
		slices.SortStableFunc(ranked[i], func(a, b match) int {
			if a.literal != b.literal {
				if a.literal {
					return -1
				}
				return 1
			}
			return cmp.Compare(b.score, a.score)
		})
		longest = max(longest, len(ranked[i]))
	}

	var results []Snippet
	seen := map[int]bool{}
	for position := range longest {
		for _, matches := range ranked {
			if position < len(matches) && !seen[matches[position].index] {
				seen[matches[position].index] = true
				results = append(results, documents[matches[position].index].snippet)
			}
		}
	}
	return results
}

// cursor resumes at a byte offset in one result. Digest ties it to the query
// and the sources it ran against, since either changes the result order.
type cursor struct {
	Digest string `json:"d"`
	Index  int    `json:"i"`
	Offset int    `json:"o"`
}

func paginate(results []Snippet, query Query, sources []storage.StoredContextSource, budget int) (Page, error) {
	token := query.Cursor
	query.Cursor = ""
	handles := make([]string, len(sources))
	for i, source := range sources {
		handles[i] = source.Handle
	}
	identity, err := json.Marshal([]any{query, handles})
	if err != nil {
		return Page{}, err
	}
	sum := sha256.Sum256(identity)
	at := cursor{Digest: hex.EncodeToString(sum[:16])}
	if token != "" {
		var resumed cursor
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || json.Unmarshal(raw, &resumed) != nil || resumed.Digest != at.Digest ||
			resumed.Index < 0 || resumed.Index >= len(results) ||
			resumed.Offset < 0 || resumed.Offset >= len(results[resumed.Index].Text) ||
			!utf8.RuneStart(results[resumed.Index].Text[resumed.Offset]) {
			return Page{}, ErrCursor
		}
		at = resumed
	}

	var page Page
	for ; at.Index < len(results); at.Index, at.Offset = at.Index+1, 0 {
		snippet := results[at.Index]
		snippet.StartLine += strings.Count(snippet.Text[:at.Offset], "\n")
		snippet.Text = snippet.Text[at.Offset:]
		runes := utf8.RuneCountInString(snippet.Text)
		if runes > budget {
			if len(page.Snippets) == 0 {
				// Only a result larger than a whole page is cut.
				end := 0
				for range budget {
					_, size := utf8.DecodeRuneInString(snippet.Text[end:])
					end += size
				}
				snippet.Text = snippet.Text[:end]
				snippet.EndLine = snippet.StartLine + strings.Count(strings.TrimSuffix(snippet.Text, "\n"), "\n")
				page.Snippets = append(page.Snippets, snippet)
				at.Offset += end
			}
			raw, err := json.Marshal(at)
			if err != nil {
				return Page{}, err
			}
			page.Next = base64.RawURLEncoding.EncodeToString(raw)
			return page, nil
		}
		budget -= runes
		page.Snippets = append(page.Snippets, snippet)
	}
	return page, nil
}
