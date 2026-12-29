package boot

import (
	"context"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/lampacconf"
)

// knownWait bounds the question how Lampac spells a source's name.
const knownWait = 5 * time.Second

// Conf is Lampac's own init.conf as «Настройки» shows it.
func (b *Booted) Conf() (lampacconf.View, error) { return b.conf.View() }

// SaveConfSource puts a source's account and proxy into init.conf. Lampac
// tells the case of a section's name apart, so a new one is spelled as its
// list of sources does, when it answers.
func (b *Booted) SaveConfSource(ctx context.Context, in lampacconf.SourceSave) error {
	ctx, cancel := context.WithTimeout(ctx, knownWait)
	defer cancel()
	var known []string
	if svc := b.Service(); svc != nil {
		if all, err := svc.LampacSources(ctx); err == nil {
			for _, s := range all {
				known = append(known, s.Name)
			}
		}
	}
	return b.conf.SaveSource(in, known)
}

// RemoveConfSource takes a source's account and proxy out of init.conf.
func (b *Booted) RemoveConfSource(name string) error { return b.conf.RemoveSource(name) }

// SaveConfProxy puts the common proxy into init.conf, or takes it out.
func (b *Booted) SaveConfProxy(in lampacconf.ProxySave) error { return b.conf.SaveProxy(in) }
