// Package model описывает структуру бинарного морфологического словаря
// и разбора слова: лемма, часть речи, набор граммем (падеж, число, род,
// время, вид и т.д.), пригодные для сериализации через encoding/gob.
package model

// Entry — один разбор конкретной словоформы: к какой лемме относится
// и какой набор граммем (тегов) её описывает.
type Entry struct {
	LemmaID uint32   // индекс леммы в Dictionary.Lemmas
	Tags    []uint16 // индексы граммем в Dictionary.Grammemes (POS + падеж/число/род/...)
}

// SuffixStat — статистика: для суффикса длиной N букв, какие наборы тегов
// и с какой частотой встречаются у слов с таким суффиксом. Используется
// для предсказания разбора слов, которых нет в словаре целиком.
type SuffixStat struct {
	Tags  []uint16
	Count uint32
}

// Dictionary — весь словарь целиком, в виде, готовом для gob-сериализации.
type Dictionary struct {
	Grammemes []string            // таблица имён граммем, напр. "NOUN","gent","plur","femn"
	Lemmas    []string            // таблица начальных форм (лемм)
	Forms     map[string][]Entry  // словоформа (в нижнем регистре) -> список разборов
	Suffixes  map[string][]SuffixStat // суффикс (последние N=1..5 букв) -> статистика тегов
}

// NewDictionary создаёт пустой словарь, готовый к заполнению.
func NewDictionary() *Dictionary {
	return &Dictionary{
		Forms:    make(map[string][]Entry),
		Suffixes: make(map[string][]SuffixStat),
	}
}
