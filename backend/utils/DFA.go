package utils

import (
	"errors"
	"sync"
)

// DFAInstance is a word list ready for matching.
type DFAInstance struct {
	DFA *DFA
	// BuffSize is the length (in characters) of the longest word: a stream
	// has to hold back BuffSize-1 characters to catch a word split between
	// two chunks.
	BuffSize int
}

// NewDFAInstance builds the matcher of words; nil when there is none.
func NewDFAInstance(words []string) *DFAInstance {
	d := &DFAInstance{DFA: &DFA{Root: NewTrieNode()}}
	for _, word := range words {
		n := len([]rune(word))
		if n == 0 {
			continue // an empty word would match everywhere
		}
		d.DFA.AddWord(word)
		d.BuffSize = max(d.BuffSize, n)
	}
	if d.BuffSize == 0 {
		return nil
	}
	return d
}

// TrieNode Define the nodes of DFA
type TrieNode struct {
	Children map[rune]*TrieNode
	IsEnd    bool
}

// NewTrieNode Create a new Trie node
func NewTrieNode() *TrieNode {
	return &TrieNode{
		Children: make(map[rune]*TrieNode),
		IsEnd:    false,
	}
}

// DFA The structure contains the root node of the DFA
type DFA struct {
	Root *TrieNode
}

// AddWord Add sensitive words to DFA
func (d *DFA) AddWord(word string) {
	node := d.Root
	for _, char := range word {
		if _, exists := node.Children[char]; !exists {
			node.Children[char] = NewTrieNode()
		}
		node = node.Children[char]
	}
	node.IsEnd = true
}

// UpdateOldWord update old word
func (d *DFA) UpdateOldWord(oldWord, newWord string) {
	d.DeleteWord(oldWord)
	d.AddWord(newWord)
}

// DeleteWord delete word
func (d *DFA) DeleteWord(word string) bool {
	result := []rune(word)
	// 辅助函数用于递归删除节点
	var deleteNode func(node *TrieNode, index int) bool
	deleteNode = func(node *TrieNode, index int) bool {
		if index == len(result) {
			// 如果该词不存在，直接返回
			if !node.IsEnd {
				return false
			}
			// 清除该词的结束标记
			node.IsEnd = false
			// 如果该节点没有子节点，可以删除
			return len(node.Children) == 0
		}

		char := result[index]
		child, exists := node.Children[char]
		if !exists {
			return false // 如果路径不存在，则不做任何操作
		}

		// 递归删除子节点
		shouldDeleteChild := deleteNode(child, index+1)
		if shouldDeleteChild {
			// 删除当前节点的子节点
			delete(node.Children, char)
			// 如果当前节点没有其他子节点且不是词尾节点，返回 true
			return len(node.Children) == 0 && !node.IsEnd
		}
		return false
	}

	// 调用递归函数删除指定的词
	return deleteNode(d.Root, 0)
}

// DeleteWordBatch delete word batch
func (d *DFA) DeleteWordBatch(words []string) {
	wg := sync.WaitGroup{}
	for _, word := range words {
		wg.Add(1)
		go func() {
			d.DeleteWord(word)
			wg.Done()
		}()
	}
	wg.Wait()
}

// Mark sets masked[i] for every character of text that is part of a word:
// of all words, also those that contain or overlap each other. masked has
// the length of text; what is set in it stays set.
func (d *DFA) Mark(text []rune, masked []bool) {
	for i := range text {
		node := d.Root
		for j := i; j < len(text); j++ {
			next, ok := node.Children[text[j]]
			if !ok {
				break
			}
			node = next
			if node.IsEnd {
				for k := i; k <= j; k++ {
					masked[k] = true
				}
			}
		}
	}
}

// Check  if the input text contains sensitive words
func (d *DFA) Check(text string) error {
	result := []rune(text)
	for i := 0; i < len(result); {
		node := d.Root
		start := i
		matched := false
		for j := i; j < len(result); j++ {
			char := result[j]
			if nextNode, exists := node.Children[char]; exists {
				node = nextNode
				if node.IsEnd {
					return errors.New("包含敏感词: " + string(result[start:j+1]))
				}
			} else {
				break
			}
		}
		if !matched {
			i++
		}
	}
	return nil
}
