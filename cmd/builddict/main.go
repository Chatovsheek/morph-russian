// builddict читает словарь OpenCorpora в формате dict.xml (скачивается
// отдельно с https://opencorpora.org/dict.php) и собирает из него
// компактный бинарный словарь (gob), который использует analyze.
//
// Формат dict.xml (упрощённо):
//
//	<lemmata>
//	  <lemma id="8">
//	    <l t="ёлка"><g v="NOUN"/><g v="inan"/><g v="femn"/></l>
//	    <f t="ёлка"><g v="NOUN"/><g v="inan"/><g v="femn"/><g v="sing"/><g v="nomn"/></f>
//	    <f t="ёлки"><g v="NOUN"/> ... <g v="sing"/><g v="gent"/></f>
//	    ...
//	  </lemma>
//	  ...
//	</lemmata>
//
// Каждый <f> (и сам <l>) уже содержит ПОЛНЫЙ набор граммем для данной
// словоформы: часть речи + падеж/число/род/время/вид и т.д.
package main

import (
	"bufio"
	"compress/bzip2"
	"encoding/gob"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"unicode/utf8"

	"morph/internal/model"
)

type gXML struct {
	V string `xml:"v,attr"`
}

type formXML struct {
	T string `xml:"t,attr"`
	G []gXML `xml:"g"`
}

type lemmaXML struct {
	ID string    `xml:"id,attr"`
	L  formXML   `xml:"l"`
	F  []formXML `xml:"f"`
}

func main() {
	inPath := flag.String("in", "", "путь к dict.xml (или dict.xml.bz2)")
	outPath := flag.String("out", "dict.bin", "путь к выходному бинарному словарю")
	maxSuffix := flag.Int("maxsuffix", 5, "максимальная длина суффикса для угадывания незнакомых слов")
	flag.Parse()

	if *inPath == "" {
		log.Fatal("укажи -in <path/to/dict.xml или dict.xml.bz2>")
	}

	f, err := os.Open(*inPath)
	if err != nil {
		log.Fatalf("не удалось открыть %s: %v", *inPath, err)
	}
	defer f.Close()

	var r io.Reader = bufio.NewReaderSize(f, 1<<20)
	if strings.HasSuffix(*inPath, ".bz2") {
		r = bzip2.NewReader(r)
	}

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

	addForm := func(lemmaID uint32, fx formXML) {
		word := strings.ToLower(fx.T)
		if word == "" {
			return
		}
		tags := make([]uint16, 0, len(fx.G))
		for _, g := range fx.G {
			if g.V == "" {
				continue
			}
			tags = append(tags, grammemeID(g.V))
		}
		dict.Forms[word] = append(dict.Forms[word], model.Entry{LemmaID: lemmaID, Tags: tags})
	}

	decoder := xml.NewDecoder(r)
	var lemmaCount, formCount int

	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			log.Fatalf("ошибка разбора XML: %v", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "lemma" {
			continue
		}
		var lx lemmaXML
		if err := decoder.DecodeElement(&lx, &se); err != nil {
			log.Fatalf("ошибка разбора <lemma>: %v", err)
		}
		if lx.L.T == "" {
			continue
		}
		lemmaID := uint32(len(dict.Lemmas))
		dict.Lemmas = append(dict.Lemmas, lx.L.T)
		lemmaCount++

		addForm(lemmaID, lx.L)
		formCount++
		for _, fx := range lx.F {
			addForm(lemmaID, fx)
			formCount++
		}

		if lemmaCount%50000 == 0 {
			fmt.Fprintf(os.Stderr, "обработано лемм: %d, форм: %d\n", lemmaCount, formCount)
		}
	}

	fmt.Fprintf(os.Stderr, "готово: лемм %d, словоформ %d, граммем %d\n",
		len(dict.Lemmas), len(dict.Forms), len(dict.Grammemes))

	buildSuffixStats(dict, *maxSuffix)

	out, err := os.Create(*outPath)
	if err != nil {
		log.Fatalf("не удалось создать %s: %v", *outPath, err)
	}
	defer out.Close()

	w := bufio.NewWriterSize(out, 1<<20)
	enc := gob.NewEncoder(w)
	if err := enc.Encode(dict); err != nil {
		log.Fatalf("ошибка сериализации словаря: %v", err)
	}
	if err := w.Flush(); err != nil {
		log.Fatalf("ошибка записи файла: %v", err)
	}

	fmt.Fprintf(os.Stderr, "словарь сохранён в %s\n", *outPath)
}

// buildSuffixStats считает, для суффиксов длиной 1..maxLen (в рунах),
// какие наборы тегов чаще всего встречаются у слов с таким окончанием.
// Это нужно, чтобы угадывать разбор слов, отсутствующих в словаре целиком
// (неологизмы, опечатки, редкие формы).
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
				if !utf8.ValidString(suf) {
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
