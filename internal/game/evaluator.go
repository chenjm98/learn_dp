package game

import "sort"

// HandRank 手牌等级
type HandRank int

const (
	HighCard      HandRank = iota // 高牌
	OnePair                       // 一对
	TwoPair                       // 两对
	ThreeOfAKind                  // 三条
	Straight                      // 顺子
	Flush                         // 同花
	FullHouse                     // 葫芦
	FourOfAKind                   // 四条
	StraightFlush                 // 同花顺
	RoyalFlush                    // 皇家同花顺
)

func (h HandRank) String() string {
	names := []string{
		"高牌", "一对", "两对", "三条", "顺子",
		"同花", "葫芦", "四条", "同花顺", "皇家同花顺",
	}
	if int(h) < len(names) {
		return names[h]
	}
	return "未知"
}

// HandResult 手牌评估结果
type HandResult struct {
	Rank      HandRank `json:"rank"`
	RankName  string   `json:"rankName"`
	BestCards []Card   `json:"bestCards"` // 最佳5张牌
	Score     int64    `json:"score"`     // 用于比较的分数
}

// EvaluateHand 评估7张牌中的最佳5张牌组合（2手牌+5公共牌）
func EvaluateHand(hand []Card, community []Card) HandResult {
	allCards := make([]Card, 0, 7)
	allCards = append(allCards, hand...)
	allCards = append(allCards, community...)

	bestResult := HandResult{Rank: HighCard, Score: 0}

	// 从7张牌中选5张的所有组合
	combos := combinations(allCards, 5)
	for _, combo := range combos {
		result := evaluate5(combo)
		if result.Score > bestResult.Score {
			bestResult = result
		}
	}

	return bestResult
}

// evaluate5 评估5张牌
func evaluate5(cards []Card) HandResult {
	sorted := make([]Card, 5)
	copy(sorted, cards)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Rank > sorted[j].Rank
	})

	isFlush := checkFlush(sorted)
	isStraight, highCard := checkStraight(sorted)

	rankCounts := make(map[Rank]int)
	for _, c := range sorted {
		rankCounts[c.Rank]++
	}

	var pairs, threes, fours []Rank
	for rank, count := range rankCounts {
		switch count {
		case 2:
			pairs = append(pairs, rank)
		case 3:
			threes = append(threes, rank)
		case 4:
			fours = append(fours, rank)
		}
	}

	// 排序以确保稳定性
	sort.Slice(pairs, func(i, j int) bool { return pairs[i] > pairs[j] })
	sort.Slice(threes, func(i, j int) bool { return threes[i] > threes[j] })

	result := HandResult{BestCards: sorted}

	switch {
	case isFlush && isStraight && highCard == Ace:
		result.Rank = RoyalFlush
		result.Score = scoreHand(RoyalFlush, []Rank{Rank(highCard)})
	case isFlush && isStraight:
		result.Rank = StraightFlush
		result.Score = scoreHand(StraightFlush, []Rank{Rank(highCard)})
	case len(fours) == 1:
		result.Rank = FourOfAKind
		kicker := getKickers(sorted, rankCounts, fours[0], 4)
		result.Score = scoreHand(FourOfAKind, append([]Rank{fours[0]}, kicker...))
	case len(threes) == 1 && len(pairs) == 1:
		result.Rank = FullHouse
		result.Score = scoreHand(FullHouse, []Rank{threes[0], pairs[0]})
	case isFlush:
		result.Rank = Flush
		ranks := getRanks(sorted)
		result.Score = scoreHand(Flush, ranks)
	case isStraight:
		result.Rank = Straight
		result.Score = scoreHand(Straight, []Rank{Rank(highCard)})
	case len(threes) == 1:
		result.Rank = ThreeOfAKind
		kickers := getKickers(sorted, rankCounts, threes[0], 3)
		result.Score = scoreHand(ThreeOfAKind, append([]Rank{threes[0]}, kickers...))
	case len(pairs) == 2:
		result.Rank = TwoPair
		kicker := getKickersExcluding(sorted, rankCounts, pairs)
		result.Score = scoreHand(TwoPair, append(pairs, kicker...))
	case len(pairs) == 1:
		result.Rank = OnePair
		kickers := getKickers(sorted, rankCounts, pairs[0], 2)
		result.Score = scoreHand(OnePair, append([]Rank{pairs[0]}, kickers...))
	default:
		result.Rank = HighCard
		ranks := getRanks(sorted)
		result.Score = scoreHand(HighCard, ranks)
	}

	result.RankName = result.Rank.String()
	return result
}

// checkFlush 检查是否为同花
func checkFlush(cards []Card) bool {
	suit := cards[0].Suit
	for _, c := range cards[1:] {
		if c.Suit != suit {
			return false
		}
	}
	return true
}

// checkStraight 检查是否为顺子，返回最大牌
func checkStraight(cards []Card) (bool, Rank) {
	ranks := getRanks(cards)
	// 去重
	unique := uniqueRanks(ranks)
	if len(unique) < 5 {
		return false, 0
	}

	// 普通顺子
	for i := 0; i <= len(unique)-5; i++ {
		if unique[i]-unique[i+4] == 4 {
			return true, unique[i]
		}
	}

	// A-2-3-4-5 特殊顺子
	if unique[0] == Rank(Ace) {
		low := unique[len(unique)-4:]
		if low[0] == Five && low[1] == Four && low[2] == Three && low[3] == Two {
			return true, Five // 最高牌为5
		}
	}

	return false, 0
}

func uniqueRanks(ranks []Rank) []Rank {
	seen := make(map[Rank]bool)
	result := make([]Rank, 0)
	for _, r := range ranks {
		if !seen[r] {
			seen[r] = true
			result = append(result, r)
		}
	}
	return result
}

func getRanks(cards []Card) []Rank {
	ranks := make([]Rank, len(cards))
	for i, c := range cards {
		ranks[i] = c.Rank
	}
	return ranks
}

func getKickers(cards []Card, counts map[Rank]int, exclude Rank, excludeCount int) []Rank {
	var kickers []Rank
	for _, c := range cards {
		if c.Rank != exclude {
			kickers = append(kickers, c.Rank)
		}
	}
	return kickers
}

func getKickersExcluding(cards []Card, counts map[Rank]int, excludes []Rank) []Rank {
	excludeMap := make(map[Rank]bool)
	for _, r := range excludes {
		excludeMap[r] = true
	}
	var kickers []Rank
	for _, c := range cards {
		if !excludeMap[c.Rank] {
			kickers = append(kickers, c.Rank)
		}
	}
	return kickers
}

// scoreHand 生成用于比较的分数
func scoreHand(handRank HandRank, tiebreakers []Rank) int64 {
	score := int64(handRank) * 1_000_000_000_000
	for i, r := range tiebreakers {
		if i >= 5 {
			break
		}
		multiplier := int64(1)
		for j := 0; j < (4 - i); j++ {
			multiplier *= 100
		}
		score += int64(r) * multiplier
	}
	return score
}

// combinations 从n张牌中选k张的所有组合
func combinations(cards []Card, k int) [][]Card {
	var result [][]Card
	var combo []Card
	var generate func(start int)
	generate = func(start int) {
		if len(combo) == k {
			tmp := make([]Card, k)
			copy(tmp, combo)
			result = append(result, tmp)
			return
		}
		for i := start; i < len(cards); i++ {
			combo = append(combo, cards[i])
			generate(i + 1)
			combo = combo[:len(combo)-1]
		}
	}
	generate(0)
	return result
}

// CompareHands 比较两手牌，返回 >0 表示hand1胜，<0 表示hand2胜，0表示平局
func CompareHands(result1, result2 HandResult) int {
	if result1.Score > result2.Score {
		return 1
	}
	if result1.Score < result2.Score {
		return -1
	}
	return 0
}
