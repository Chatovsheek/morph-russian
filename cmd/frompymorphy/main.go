// frompymorphy строит бинарный словарь dict.bin (в том же формате,
// который использует cmd/analyze) не из dict.xml OpenCorpora, а из уже
// скомпилированного словаря pymorphy2 (pymorphy2-dicts-ru / pymorphy3-dicts-ru).
//
// Такой словарь можно получить БЕЗ Python и без opencorpora.org: он
// распространяется как обычный .whl-файл на PyPI, а .whl — это zip-архив,
// который открывается любым архиватором:
//
//	curl -L -o pymorphy2-dicts-ru.whl \
//	  https://files.pythonhosted.org/.../pymorphy2_dicts_ru-....whl
//	unzip pymorphy2-dicts-ru.whl -d dictdata
//
// Внутри, в папке pymorphy2_dicts_ru/data/, лежат:
//
//	words.dawg   — словоформа -> список (paradigm_id, form_index)
//	paradigms.array — таблица парадигм словоизменения
//	suffixes.json, grammemes.json, gramtab-opencorpora-int.json, meta.json
//
// Формат words.dawg/paradigms.array — открытый (dawgdic C++ / DAWG-Python),
// его чтение реализовано в internal/dawg по образцу эталонной чистой
// Python-реализации; результат сверен вручную на реальных словах и на
// количестве записей (5 140 055 — совпадает с meta.json дистрибутива).
package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/gob"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"morph/internal/dawg"
	"morph/internal/model"
)

func loadJSONStrings(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("не удалось прочитать %s: %v", path, err)
	}
	var out []string
	if err := json.Unmarshal(b, &out); err != nil {
		log.Fatalf("ошибка разбора %s: %v", path, err)
	}
	return out
}

type meta struct {
	CompileOptions struct {
		ParadigmPrefixes []string `json:"paradigm_prefixes"`
	} `json:"compile_options"`
}

func loadMeta(path string) meta {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("не удалось прочитать %s: %v", path, err)
	}
	// meta.json — это список пар [ключ, значение], а не объект.
	var pairs [][]json.RawMessage
	if err := json.Unmarshal(b, &pairs); err != nil {
		log.Fatalf("ошибка разбора meta.json: %v", err)
	}
	var m meta
	for _, p := range pairs {
		if len(p) != 2 {
			continue
		}
		var key string
		if err := json.Unmarshal(p[0], &key); err != nil {
			continue
		}
		if key == "compile_options" {
			if err := json.Unmarshal(p[1], &m.CompileOptions); err != nil {
				log.Fatalf("ошибка разбора compile_options: %v", err)
			}
		}
	}
	return m
}

// paradigms.array: little-endian uint16 count, затем для каждой парадигмы
// little-endian uint16 длина и то самое число little-endian uint16 значений.
func loadParadigms(path string) [][]uint16 {
	f, err := os.Open(path)
	if err != nil {
		log.Fatalf("не удалось открыть %s: %v", path, err)
	}
	defer f.Close()

	var count uint16
	if err := binary.Read(f, binary.LittleEndian, &count); err != nil {
		log.Fatalf("ошибка чтения paradigms.array: %v", err)
	}
	paradigms := make([][]uint16, count)
	for i := 0; i < int(count); i++ {
		var length uint16
		if err := binary.Read(f, binary.LittleEndian, &length); err != nil {
			log.Fatalf("ошибка чтения paradigms.array: %v", err)
		}
		para := make([]uint16, length)
		if err := binary.Read(f, binary.LittleEndian, para); err != nil {
			log.Fatalf("ошибка чтения paradigms.array: %v", err)
		}
		paradigms[i] = para
	}
	return paradigms
}

func loadWordsDawg(path string) (*dawg.Dictionary, *dawg.Guide) {
	f, err := os.Open(path)
	if err != nil {
		log.Fatalf("не удалось открыть %s: %v", path, err)
	}
	defer f.Close()

	d := &dawg.Dictionary{}
	if err := d.Read(f); err != nil {
		log.Fatalf("ошибка чтения words.dawg (dictionary): %v", err)
	}
	g := &dawg.Guide{}
	if err := g.Read(f); err != nil {
		log.Fatalf("ошибка чтения words.dawg (guide): %v", err)
	}
	return d, g
}

func buildStem(para []uint16, idx uint16, suffixes, prefixes []string, word string) (string, bool) {
	n := len(para) / 3
	if int(idx) >= n {
		return "", false
	}
	prefixID := para[n*2+int(idx)]
	suffixID := para[int(idx)]
	if int(prefixID) >= len(prefixes) || int(suffixID) >= len(suffixes) {
		return "", false
	}
	prefix := prefixes[prefixID]
	suffix := suffixes[suffixID]

	if len(word) < len(prefix)+len(suffix) {
		return "", false
	}
	stem := word[len(prefix):]
	if suffix != "" {
		stem = stem[:len(stem)-len(suffix)]
	}
	return stem, true
}

func buildNormalForm(para []uint16, suffixes, prefixes []string, idx uint16, word string) string {
	if idx == 0 {
		return word
	}
	stem, ok := buildStem(para, idx, suffixes, prefixes, word)
	if !ok {
		return word
	}
	n := len(para) / 3
	normalPrefixID := para[n*2+0]
	normalSuffixID := para[0]
	return prefixes[normalPrefixID] + stem + suffixes[normalSuffixID]
}

// splitTags разбивает внутренний формат тега OpenCorpora
// ("NOUN,inan,masc sing,nomn") на плоский список отдельных граммем.
func splitTags(tag string) []string {
	fields := strings.FieldsFunc(tag, func(r rune) bool {
		return r == ',' || r == ' '
	})
	return fields
}

func main() {
	dataDir := flag.String("data", "", "путь к папке data/ из распакованного pymorphy*-dicts-ru")
	outPath := flag.String("out", "dict.bin", "путь к выходному dict.bin")
	maxSuffix := flag.Int("maxsuffix", 5, "макс. длина суффикса для угадывания незнакомых слов")
	flag.Parse()

	if *dataDir == "" {
		log.Fatal("укажи -data <путь к папке data/>")
	}
	f := func(name string) string { return filepath.Join(*dataDir, name) }

	fmt.Fprintln(os.Stderr, "читаю suffixes.json / gramtab / meta / paradigms.array...")
	suffixes := loadJSONStrings(f("suffixes.json"))
	gramtab := loadJSONStrings(f("gramtab-opencorpora-int.json"))
	m := loadMeta(f("meta.json"))
	prefixes := m.CompileOptions.ParadigmPrefixes
	if len(prefixes) == 0 {
		prefixes = []string{""}
	}
	paradigms := loadParadigms(f("paradigms.array"))
	fmt.Fprintf(os.Stderr, "суффиксов: %d, тегов: %d, парадигм: %d, префиксов: %v\n",
		len(suffixes), len(gramtab), len(paradigms), prefixes)

	fmt.Fprintln(os.Stderr, "читаю words.dawg...")
	d, g := loadWordsDawg(f("words.dawg"))

	dict := model.NewDictionary()
	grammemeIndex := make(map[string]uint16)
	grammemeID := func(name string) uint16 {
		if id, ok := grammemeIndex[name]; ok {
			return id
		}
		id := uint16(len(dict.Grammemes))
		grammemeIndex[name] = id
		dict.Grammemes = append(dict.Grammemes, name)
		return id
	}
	lemmaIndex := make(map[string]uint32)
	lemmaID := func(name string) uint32 {
		if id, ok := lemmaIndex[name]; ok {
			return id
		}
		id := uint32(len(dict.Lemmas))
		lemmaIndex[name] = id
		dict.Lemmas = append(dict.Lemmas, name)
		return id
	}

	fmt.Fprintln(os.Stderr, "перебираю все словоформы (это займёт несколько секунд)...")
	c := dawg.NewCompleter(d, g)
	c.Start(dawg.Root, nil)

	var total, skipped int
	for c.Next() {
		full := c.Key
		sep := strings.IndexByte(string(full), 0x01)
		if sep < 0 {
			skipped++
			continue
		}
		word := string(full[:sep])
		blob := strings.TrimRight(string(full[sep+1:]), "\n")
		raw, err := base64.StdEncoding.DecodeString(blob)
		if err != nil || len(raw) != 4 {
			skipped++
			continue
		}
		paraID := binary.BigEndian.Uint16(raw[0:2])
		idx := binary.BigEndian.Uint16(raw[2:4])
		if int(paraID) >= len(paradigms) {
			skipped++
			continue
		}
		para := paradigms[paraID]
		n := len(para) / 3
		if int(idx) >= n {
			skipped++
			continue
		}
		tagID := para[n+int(idx)]
		if int(tagID) >= len(gramtab) {
			skipped++
			continue
		}
		tagStr := gramtab[tagID]
		normal := buildNormalForm(para, suffixes, prefixes, idx, word)

		tags := splitTags(tagStr)
		tagIDs := make([]uint16, len(tags))
		for i, t := range tags {
			tagIDs[i] = grammemeID(t)
		}

		dict.Forms[word] = append(dict.Forms[word], model.Entry{
			LemmaID: lemmaID(normal),
			Tags:    tagIDs,
		})
		total++
		if total%500000 == 0 {
			fmt.Fprintf(os.Stderr, "  обработано форм: %d\n", total)
		}
	}
	fmt.Fprintf(os.Stderr, "готово: форм %d, пропущено %d, лемм %d, граммем %d\n",
		total, skipped, len(dict.Lemmas), len(dict.Grammemes))

	fmt.Fprintln(os.Stderr, "строю суффиксную статистику для угадывания незнакомых слов...")
	buildSuffixStats(dict, *maxSuffix)

	fmt.Fprintf(os.Stderr, "записываю %s...\n", *outPath)
	out, err := os.Create(*outPath)
	if err != nil {
		log.Fatalf("не удалось создать %s: %v", *outPath, err)
	}
	defer out.Close()
	enc := gob.NewEncoder(out)
	if err := enc.Encode(dict); err != nil {
		log.Fatalf("ошибка сериализации словаря: %v", err)
	}
	fmt.Fprintf(os.Stderr, "словарь сохранён в %s\n", *outPath)
}

// buildSuffixStats — та же логика, что и в cmd/builddict.
func buildSuffixStats(dict *model.Dictionary, maxLen int) {
	type key struct {
		suffix string
		tagKey string
	}
	counts := make(map[key]*model.SuffixStat)

	tagKeyOf := func(tags []uint16) string {
		var sb strings.Builder
		for _, t := range tags {
			fmt.Fprintf(&sb, "%d,", t)
		}
		return sb.String()
	}

	for word, entries := range dict.Forms {
		runes := []rune(word)
		for _, e := range entries {
			tk := tagKeyOf(e.Tags)
			for n := 1; n <= maxLen; n++ {
				if n > len(runes) {
					break
				}
				suf := string(runes[len(runes)-n:])
				if !validUTF8(suf) {
					continue
				}
				k := key{suffix: suf, tagKey: tk}
				if st, ok := counts[k]; ok {
					st.Count++
				} else {
					counts[k] = &model.SuffixStat{Tags: e.Tags, Count: 1}
				}
			}
		}
	}

	for k, st := range counts {
		dict.Suffixes[k.suffix] = append(dict.Suffixes[k.suffix], *st)
	}
}

func validUTF8(s string) bool {
	for _, r := range s {
		if r == 0xFFFD {
			return false
		}
	}
	return true
}

var _ = io.EOF
