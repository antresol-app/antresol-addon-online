package boot

import (
	"cmp"
	"context"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/lampacconf"
)

// knownWait bounds the question how Lampac spells a source's name.
const knownWait = 5 * time.Second

// confApplied is when Lampac has a changed init.conf in force: it looks at the
// file once a second.
const confApplied = 3 * time.Second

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
	return b.confChanged(b.conf.SaveSource(in, known))
}

// RemoveConfSource takes a source's account and proxy out of init.conf.
func (b *Booted) RemoveConfSource(name string) error {
	return b.confChanged(b.conf.RemoveSource(name))
}

// SaveConfProxy puts the common proxy into init.conf, or takes it out.
func (b *Booted) SaveConfProxy(in lampacconf.ProxySave) error {
	return b.confChanged(b.conf.SaveProxy(in))
}

// confChanged has the service ask Lampac's sources anew once a change that was
// saved (err nil) is in force: sooner, their old answers would be kept again.
func (b *Booted) confChanged(err error) error {
	if err == nil {
		time.AfterFunc(cmp.Or(b.confApplied, confApplied), func() {
			if !b.closed.Load() {
				b.Service().SetupChanged()
			}
		})
	}
	return err
}
