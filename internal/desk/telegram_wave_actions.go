package desk

import (
	"context"
	"errors"

	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
)

var _ plugindesk.TelegramWaveDeskActions = appTelegramActions{}

func toPluginTelegramWaveState(st runtime.TelegramWaveState) plugindesk.TelegramWaveState {
	return plugindesk.TelegramWaveState{
		Mode:         st.Mode,
		MaxParallel:  st.MaxParallel,
		WaveBudget:   st.WaveBudget,
		ActiveRuns:   st.ActiveRuns,
		PendingCards: st.PendingCards,
	}
}

func (a appTelegramActions) GetWaveState(ctx context.Context) (plugindesk.TelegramWaveState, error) {
	if a.TelegramDeskBridge == nil {
		return plugindesk.TelegramWaveState{}, errors.New("telegram bridge: desk app database unavailable")
	}
	st, err := a.TelegramDeskBridge.GetWaveState(ctx)
	if err != nil {
		return plugindesk.TelegramWaveState{}, err
	}
	return toPluginTelegramWaveState(st), nil
}

func (a appTelegramActions) UpdateWaveControl(ctx context.Context, action, value string) (plugindesk.TelegramWaveState, error) {
	if a.TelegramDeskBridge == nil {
		return plugindesk.TelegramWaveState{}, errors.New("telegram bridge: desk app database unavailable")
	}
	st, err := a.TelegramDeskBridge.UpdateWaveControl(ctx, action, value)
	if err != nil {
		return plugindesk.TelegramWaveState{}, err
	}
	return toPluginTelegramWaveState(st), nil
}
