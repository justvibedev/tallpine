package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/httpd/apitypes"
)

type sendOptions struct {
	session         string
	message         string
	steer           bool
	interrupt       bool
	clientMessageID string
	recoverOnly     bool
	relayOwner      string
}

func newSendCommand(ctx *commandContext) *cobra.Command {
	var opts sendOptions
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Send a message to a running agent session",
		Long: `Send a message to a running agent session and report what happened to it:
"delivered" (written to the session; for a terminal that does not prove the
agent has read it), "queued for next turn" (accepted, but the
agent will only see it after its current turn or an interface transition),
"delivery unconfirmed" (the session's provider refused its login, so the
attempt reaches the agent only if that login was renewed; do not resend until
the turn ends) or "duplicate" (a message with that id was already accepted), with a
delivery id when one exists. A message the agent cannot take right now is
refused with an error instead of being silently dropped.

--relay-owner-message passes on a message the owner typed in your own chat
(its id, or "last" for the newest one). Tallpine checks it is the owner's own
turn and delivers it verbatim in a daemon-stamped block the receiver can
trust; your --message text stays your own, untrusted words. It is refused
when the message is not one the owner typed.

A Chat agent that cannot take messages mid-turn (for example Kiro) sees a
queued message only when its current turn ends, which can be a long time; the
queued report says how long that turn has been running. --interrupt cancels
that running turn instead and delivers the queued messages, this one included,
right away. Work the turn had in flight (a running command, unsaved reasoning)
is lost, so use it for corrections that cannot wait.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return ctx.sendMessage(cmd.Context(), opts)
		},
	}
	cmd.Flags().StringVar(&opts.session, "session", "", "Session id (required)")
	cmd.Flags().StringVar(&opts.message, "message", "", "Message body (required unless --recover-only)")
	cmd.Flags().BoolVar(&opts.steer, "steer", false, "Steer an active Chat turn, or start the next turn when idle")
	cmd.Flags().StringVar(&opts.clientMessageID, "client-message-id", "", "Stable steering delivery handle")
	cmd.Flags().BoolVar(&opts.recoverOnly, "recover-only", false, "Recover a steering result without contacting the provider")
	cmd.Flags().BoolVar(&opts.interrupt, "interrupt", false, "If the message would queue behind a running Chat turn, cancel that turn and deliver now")
	cmd.Flags().StringVar(&opts.relayOwner, "relay-owner-message", "", "Relay an owner message from your own chat, verified by Tallpine (id, or last)")
	return cmd
}

func (c *commandContext) sendMessage(ctx context.Context, opts sendOptions) error {
	if opts.recoverOnly && !opts.steer {
		return usageError{errors.New("usage: --recover-only requires --steer")}
	}
	if strings.TrimSpace(opts.clientMessageID) != "" && !opts.steer {
		return usageError{errors.New("usage: --client-message-id requires --steer")}
	}
	if opts.recoverOnly && strings.TrimSpace(opts.clientMessageID) == "" {
		return usageError{errors.New("usage: --recover-only requires --client-message-id")}
	}
	if opts.interrupt && opts.steer {
		return usageError{errors.New("usage: --interrupt cannot be combined with --steer")}
	}
	if strings.TrimSpace(opts.relayOwner) != "" && opts.steer {
		return usageError{errors.New("usage: --relay-owner-message cannot be combined with --steer")}
	}
	if !opts.recoverOnly && strings.TrimSpace(opts.message) == "" {
		return usageError{errors.New("usage: --message is required")}
	}
	message := opts.message
	if sender := strings.TrimSpace(brand.Getenv("SESSION_ID")); !opts.recoverOnly && sender != "" {
		message = "[from " + sender + "] " + message
	}
	session := strings.TrimSpace(opts.session)
	if session == "" {
		return usageError{errors.New("usage: --session is required")}
	}

	// PathEscape: session ids are already "-"/digit safe, but may later come
	// from sanitized issue refs; keep the URL well-formed regardless.
	path := "sessions/" + url.PathEscape(session)
	if !opts.steer {
		var res apitypes.SendSessionMessageResponse
		if err := c.postJSON(ctx, path+"/send", apitypes.SendSessionMessageRequest{Message: message, SenderSessionID: strings.TrimSpace(brand.Getenv("SESSION_ID")), UserAuthored: strings.TrimSpace(brand.Getenv("SESSION_ID")) == "", RelayOwnerMessage: strings.TrimSpace(opts.relayOwner), Interrupt: opts.interrupt}, &res); err != nil {
			return err
		}
		_, err := fmt.Fprintln(c.deps.Out, describeSendOutcome(session, res, c.deps.Now()))
		return err
	}
	return c.steerMessage(ctx, path, message, strings.TrimSpace(opts.clientMessageID), opts.recoverOnly)
}

func (c *commandContext) steerMessage(
	ctx context.Context,
	sessionPath, message, clientMessageID string,
	recoverOnly bool,
) error {
	if clientMessageID == "" {
		clientMessageID = uuid.NewString()
	}
	var result apitypes.SteerOrSendConversationResponse
	err := c.postJSON(ctx, sessionPath+"/conversation/steer-or-send", apitypes.SteerConversationRequest{
		Text: message, ClientMessageID: clientMessageID, SenderSessionID: strings.TrimSpace(brand.Getenv("SESSION_ID")), RecoverOnly: recoverOnly,
	}, &result)
	if err != nil {
		var responseErr apiResponseError
		hasResponseErr := errors.As(err, &responseErr)
		if hasResponseErr && responseErr.ErrorBody.Code == "CHAT_STEER_UNCERTAIN" {
			if recoverOnly {
				return fmt.Errorf("%w; delivery handle %s remains unresolved and was not resent", err, clientMessageID)
			}
			return fmt.Errorf(
				"%w; recover this delivery without resending it: tallpine send --session %s --steer --recover-only --client-message-id %s",
				err, strings.TrimPrefix(sessionPath, "sessions/"), clientMessageID)
		}
		if errors.Is(err, errDaemonUnavailable) || !hasResponseErr || responseErr.StatusCode >= 500 {
			return fmt.Errorf(
				"%w; outcome is unknown for delivery handle %s; retry safely with --client-message-id %s",
				err, clientMessageID, clientMessageID)
		}
		return err
	}

	if result.Outcome == "steered" {
		if recoverOnly {
			_, _ = fmt.Fprintf(c.deps.Out,
				"Recovered steering receipt for turn %s with delivery handle %s; agent action is not confirmed.\n",
				result.ProviderTurnID, clientMessageID)
			return nil
		}
		_, _ = fmt.Fprintf(c.deps.Out,
			"Steering accepted by provider for active turn %s with delivery handle %s; agent action is not confirmed.\n",
			result.ProviderTurnID, clientMessageID)
		return nil
	}
	if result.Duplicate {
		_, _ = fmt.Fprintln(c.deps.Out, "Message was already accepted; delivery state is unchanged.")
		return nil
	}
	_, _ = fmt.Fprintf(c.deps.Out,
		"No active turn to steer. Message accepted as a normal Chat turn in %s state with delivery handle %s; provider delivery is not confirmed.\n",
		result.State, clientMessageID)
	return nil
}

// describeSendOutcome tells the caller whether the message reached the agent or
// is waiting for it, so a send to a busy session is not mistaken for delivery.
func describeSendOutcome(session string, res apitypes.SendSessionMessageResponse, now time.Time) string {
	handle := ""
	if res.DeliveryID != "" {
		handle = " (id " + res.DeliveryID + ")"
	}
	switch res.Outcome {
	case "delivered":
		if res.WaitingOnInput {
			return "delivered to " + session + handle + " into its running turn, which was waiting on an in-chat question"
		}
		return "delivered to " + session + handle
	case "reauth_required":
		return "accepted for " + session + handle + " but delivery is unconfirmed: its provider refused the login on an earlier turn, so this attempt reaches the agent only if that login has since been renewed. Do not resend yet: it could deliver twice. Once the turn ends, if `tallpine session ls` still shows sign-in required, the attempt failed: run the harness login, then send again"
	case "duplicate":
		return "not sent to " + session + ": a message with this id was already accepted; its delivery state is not reported"
	case "queued":
		if res.WaitingOnInput {
			return "queued for next turn in " + session + handle + "; NOT delivered yet: its running turn is waiting on an in-chat question, so the agent sees this only after that question is answered in the app"
		}
		if held, err := time.Parse(time.RFC3339, res.HeldUntil); err == nil {
			return "queued for " + session + handle + "; NOT delivered yet: held until " + held.Local().Format("15:04") + " by usage-limit pause (sooner if its account completes a turn)"
		}
		if started, err := time.Parse(time.RFC3339, res.TurnRunningSince); err == nil {
			return describeQueuedBehindTurn(session, handle, res.InterruptedTurn, now.Sub(started))
		}
		return "queued for next turn in " + session + handle + "; the agent will see it after its current work"
	default:
		return "sent to " + session + "; delivery outcome not reported by the daemon"
	}
}

// describeQueuedBehindTurn is loud on purpose (B867): a message queued behind a
// long Chat turn can sit unseen for an hour, and the sender has to know that
// to decide whether to wait or interrupt.
func describeQueuedBehindTurn(session, handle string, interrupted bool, running time.Duration) string {
	age := running.Round(time.Minute).String()
	if running < time.Minute {
		age = "under a minute"
	}
	age = strings.TrimSuffix(age, "0s")
	if interrupted {
		return "QUEUED for " + session + handle + ": interrupted its running turn (running " + age +
			") so this message is delivered next; work that turn had in flight was cancelled"
	}
	return "QUEUED, NOT delivered: " + session + handle + " is in a turn that has been running for " + age +
		" and cannot take messages mid-turn; the agent sees this only when that turn ends. If it cannot wait, " +
		"send the correction with --interrupt to cancel the running turn and deliver queued messages now"
}
