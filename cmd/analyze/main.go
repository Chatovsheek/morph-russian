// analyze читает текстовый файл, извлекает из него русские слова,
// для каждого выдаёт разбор (лемма + часть речи + падеж/число/род/...),
// используя бинарный словарь, собранный утилитой builddict, и пишет
// результат построчно в выходной файл.
//
// Если слова нет в словаре целиком, оно помечается как "угадано" и его
// теги предсказываются по статистике суффиксов (аналогично тому, как
// работают анализаторы типа pymorphy2 для неизвестных слов).
package main

import (
	"bufio"
	"encoding/gob"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"unicode"

	"morph/internal/model"
)

func main() {
	dictPath := flag.String("dict", "dict.bin", "путь к бинарному словарю (из builddict)")
	inPath := flag.String("in", "", "входной текстовый файл")
	outPath := flag.String("out", "", "выходной текстовый файл с разбором")
	flag.Parse()

	if *inPath == "" || *outPath == "" {
		log.Fatal("укажи -in <входной файл> -out <выходной файл>")
	}

	dict := loadDict(*dictPath)

	in, err := os.Open(*inPath)
	if err != nil {
		log.Fatalf("не удалось открыть %s: %v", *inPath, err)
	}
	defer in.Close()

	out, err := os.Create(*outPath)
	if err != nil {
		log.Fatalf("не удалось создать %s: %v", *outPath, err)
	}
	defer out.Close()

	reader := bufio.NewReaderSize(in, 1<<20)
	writer := bufio.NewWriterSize(out, 1<<20)
	defer writer.Flush()

	rawBytes, err := io.ReadAll(reader)
	if err != nil {
		log.Fatalf("ошибка чтения входного файла: %v", err)
	}
	data := string(rawBytes)

	words := tokenize(data)
	for _, word := range words {
		line := analyzeWord(dict, word)
		if _, err := writer.WriteString(line + "\n"); err != nil {
			log.Fatalf("ошибка записи выходного файла: %v", err)
		}
	}

	fmt.Fprintf(os.Stderr, "обработано слов: %d, результат в %s\n", len(words), *outPath)
}

func loadDict(path string) *model.Dictionary {
	f, err := os.Open(path)
	if err != nil {
		log.Fatalf("не удалось открыть словарь %s: %v (сначала запусти builddict)", path, err)
	}
	defer f.Close()

	dict := &model.Dictionary{}
	dec := gob.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	if err := dec.Decode(dict); err != nil {
		log.Fatalf("ошибка чтения словаря %s: %v", path, err)
	}
	return dict
}

// tokenize выделяет из текста последовательности русских букв как слова,
// игнорируя пунктуацию, цифры и латиницу.
func tokenize(text string) []string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, r := range text {
		if isRussianLetter(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return words
}

func isRussianLetter(r rune) bool {
	return unicode.Is(unicode.Cyrillic, r)
}

// analyzeWord собирает одну строку результата для слова: либо словарные
// разборы (может быть несколько — омонимия форм), либо предсказанный
// разбор по суффиксу, либо пометку "неизвестно".
func analyzeWord(dict *model.Dictionary, word string) string {
	lower := strings.ToLower(word)

	if entries, ok := dict.Forms[lower]; ok {
		parts := make([]string, 0, len(entries))
		for _, e := range entries {
			parts = append(parts, formatEntry(dict, e))
		}
		return fmt.Sprintf("%s\tсловарь\t%s", word, strings.Join(parts, " | "))
	}

	if tags, ok := guessBySuffix(dict, lower); ok {
		return fmt.Sprintf("%s\tугадано\tлемма=?  %s", word, formatTags(dict, tags))
	}

	return fmt.Sprintf("%s\tнеизвестно\t-", word)
}

func formatEntry(dict *model.Dictionary, e model.Entry) string {
	lemma := "?"
	if int(e.LemmaID) < len(dict.Lemmas) {
		lemma = dict.Lemmas[e.LemmaID]
	}
	return fmt.Sprintf("лемма=%s  %s", lemma, formatTags(dict, e.Tags))
}

func formatTags(dict *model.Dictionary, tags []uint16) string {
	names := make([]string, 0, len(tags))
	for _, t := range tags {
		if int(t) < len(dict.Grammemes) {
			names = append(names, dict.Grammemes[t])
		}
	}
	return strings.Join(names, ",")
}

// guessBySuffix ищет самый длинный известный суффикс слова и возвращает
// самый частотный набор тегов, встречавшийся у слов с таким суффиксом.
func guessBySuffix(dict *model.Dictionary, word string) ([]uint16, bool) {
	runes := []rune(word)
	for n := 5; n >= 1; n-- {
		if n > len(runes) {
			continue
		}
		suf := string(runes[len(runes)-n:])
		stats, ok := dict.Suffixes[suf]
		if !ok || len(stats) == 0 {
			continue
		}
		best := stats[0]
		for _, s := range stats[1:] {
			if s.Count > best.Count {
				best = s
			}
		}
		return best.Tags, true
	}
	return nil, false
}
