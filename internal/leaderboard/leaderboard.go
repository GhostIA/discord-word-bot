// Package leaderboard ranks users by count and renders the result.
package leaderboard

import "github.com/bwmarrin/discordgo"

// Entry is one row of the leaderboard.
type Entry struct {
	UserID string
	Count  int
}

// Top returns at most limit entries, ordered from highest to lowest count.
func Top(counts map[string]int, limit int) []Entry {
	return nil
}

// Embed renders entries as a Discord embed for word.
func Embed(word string, entries []Entry) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{}
}
