package bot

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/bwmarrin/discordgo"
)

const (
	leaderboardCommand = "leaderboard"

	// refreshButtonID identifies the refresh button. Discord stores it with
	// each message, so changing it breaks the buttons on existing messages.
	refreshButtonID = "leaderboard:refresh"

	errorReply = "Sorry, the leaderboard is not available right now. Please try again later."

	// scanningNote is shown under a leaderboard that is still incomplete.
	scanningNote = "Still counting older messages. Refresh to update."
)

// onMessageCreate counts the word in a new guild message, or leaves that to the
// scan of the channel's history if it has not caught up.
func (b *Bot) onMessageCreate(_ *discordgo.Session, m *discordgo.MessageCreate) {
	if m.Message == nil || m.GuildID == "" {
		return
	}
	id, err := strconv.ParseUint(m.ID, 10, 64)
	if err != nil {
		b.log.Error("ignored a message with an invalid ID", "error", err)
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	n := b.matches(m.Message)

	ch := b.channels[m.ChannelID]
	if ch == nil {
		// For example, a new channel or thread.
		ch = b.enqueue(m.GuildID, m.ChannelID)
	}
	if !ch.live {
		if n > 0 {
			ch.pending = append(ch.pending, match{id: id, userID: m.Author.ID, n: n})
		}
		return
	}
	if id <= ch.scanned {
		return
	}
	if n > 0 {
		if err := b.store.Record(m.GuildID, b.cfg.Word, m.ChannelID, max(id, ch.newest), map[string]int{m.Author.ID: n}); err != nil {
			b.log.Error("failed to store count, will retry", "guild", m.GuildID, "user", m.Author.ID, "error", err)
			// Scan again from the last message that was stored.
			ch.live = false
			ch.pending = append(ch.pending, match{id: id, userID: m.Author.ID, n: n})
			b.requeue(m.ChannelID)
			return
		}
		ch.saved = max(id, ch.newest)
	}
	ch.newest = max(id, ch.newest)
}

// matches returns how often the word occurs in a message that a person sent,
// and 0 for any other message.
func (b *Bot) matches(m *discordgo.Message) int {
	if m.Author == nil || m.Author.Bot || m.WebhookID != "" {
		return 0
	}
	// Other types are system messages, whose content the author did not say:
	// for example, the name of a new thread.
	if m.Type != discordgo.MessageTypeDefault && m.Type != discordgo.MessageTypeReply {
		return 0
	}
	return b.count(m.Content, b.cfg.Word)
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

	embed := b.embed(b.cfg.Word, b.top(counts, b.cfg.LeaderboardSize))
	b.mu.Lock()
	if b.scanning(guildID) {
		embed.Footer = &discordgo.MessageEmbedFooter{Text: scanningNote}
	}
	b.mu.Unlock()

	return &discordgo.InteractionResponseData{
		Embeds: []*discordgo.MessageEmbed{embed},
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
