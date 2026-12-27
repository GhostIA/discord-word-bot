package bot

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/bwmarrin/discordgo"
)

const (
	leaderboardCommand = "leaderboard"

	// refreshButtonID identifies the refresh button. Discord stores it with
	// each message, so changing it breaks the buttons on existing messages.
	refreshButtonID = "leaderboard:refresh"

	errorReply = "Sorry, the leaderboard is not available right now. Please try again later."
)

// onMessageCreate counts the word in messages that people send in guilds.
func (b *Bot) onMessageCreate(_ *discordgo.Session, m *discordgo.MessageCreate) {
	if m.Message == nil || m.Author == nil || m.Author.Bot || m.WebhookID != "" || m.GuildID == "" {
		return
	}
	// Other types are system messages, whose content the author did not say:
	// for example, the name of a new thread.
	if m.Type != discordgo.MessageTypeDefault && m.Type != discordgo.MessageTypeReply {
		return
	}

	b.counting.RLock()
	defer b.counting.RUnlock()
	if b.stopped {
		return
	}

	n := b.count(m.Content, b.cfg.Word)
	if n <= 0 {
		return
	}
	if err := b.store.Add(m.GuildID, b.cfg.Word, m.Author.ID, n); err != nil {
		b.log.Error("failed to store count", "guild", m.GuildID, "user", m.Author.ID, "error", err)
	}
}

// onInteractionCreate serves the leaderboard command and its refresh button.
func (b *Bot) onInteractionCreate(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Interaction == nil || i.GuildID == "" {
		return
	}

	var responseType discordgo.InteractionResponseType
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		if i.ApplicationCommandData().Name != leaderboardCommand {
			return
		}
		responseType = discordgo.InteractionResponseChannelMessageWithSource
	case discordgo.InteractionMessageComponent:
		if i.MessageComponentData().CustomID != refreshButtonID {
			return
		}
		responseType = discordgo.InteractionResponseUpdateMessage
	default:
		return
	}

	resp := &discordgo.InteractionResponse{Type: responseType}
	data, err := b.renderLeaderboard(i.GuildID)
	if err != nil {
		b.log.Error("failed to build leaderboard", "guild", i.GuildID, "error", err)
		// Always a new message, so a failed refresh keeps the old leaderboard.
		resp.Type = discordgo.InteractionResponseChannelMessageWithSource
		data = &discordgo.InteractionResponseData{
			Content: errorReply,
			Flags:   discordgo.MessageFlagsEphemeral,
		}
	}
	// An empty, non-nil Parse list tells Discord to allow no mentions.
	data.AllowedMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
	resp.Data = data

	if err := s.InteractionRespond(i.Interaction, resp); err != nil {
		b.log.Error("failed to respond to interaction", "guild", i.GuildID, "error", withoutURL(err))
	}
}

// renderLeaderboard returns the guild's current leaderboard message.
func (b *Bot) renderLeaderboard(guildID string) (*discordgo.InteractionResponseData, error) {
	counts, err := b.store.Counts(guildID, b.cfg.Word)
	if err != nil {
		return nil, fmt.Errorf("read counts: %w", err)
	}

	entries := b.top(counts, b.cfg.LeaderboardSize)
	return &discordgo.InteractionResponseData{
		Embeds: []*discordgo.MessageEmbed{b.embed(b.cfg.Word, entries)},
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    "Refresh",
					Style:    discordgo.SecondaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "🔄"},
					CustomID: refreshButtonID,
				},
			}},
		},
	}, nil
}

// withoutURL strips the request URL from HTTP client errors, because the URL
// of an interaction response contains the interaction's token.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
