// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"errors"
	"net/netip"
	"slices"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// JobNetwork is the network one job's container joins.
// ResolvConf is the host file the container sees as /etc/resolv.conf. The
// engine's own resolver file names a loopback address, which the builder
// does not hand on to its build steps, so the file is mounted instead.
type JobNetwork struct {
	Name       string
	Address    netip.Addr
	ResolvConf string
}

// Networks makes and removes a job's own network. Attach is safe to repeat
// and answers the same network for a job. Release is called after the job's
// container is gone and does nothing for a job without a network.
type Networks interface {
	Attach(context.Context, JobSpec) (JobNetwork, error)
	Current(JobSpec) (JobNetwork, bool, error)
	Release(context.Context, JobSpec) error
}

// UseNetworks sets who makes the job networks. It is called before any job
// is created.
func (n *NativeJobs) UseNetworks(networks Networks) { n.networks = networks }

// joined is options with the container placed in the job's network.
func joined(options client.ContainerCreateOptions, network JobNetwork) client.ContainerCreateOptions {
	host := *options.HostConfig
	host.NetworkMode = container.NetworkMode(network.Name)
	if network.ResolvConf != "" {
		host.Mounts = append(slices.Clone(host.Mounts), mount.Mount{Type: mount.TypeBind, Source: network.ResolvConf, Target: "/etc/resolv.conf", ReadOnly: true, BindOptions: &mount.BindOptions{Propagation: mount.PropagationRPrivate}})
	}
	options.HostConfig = &host
	options.NetworkingConfig = &dockernet.NetworkingConfig{EndpointsConfig: map[string]*dockernet.EndpointSettings{
		network.Name: {IPAMConfig: &dockernet.EndpointIPAMConfig{IPv4Address: network.Address}},
	}}
	return options
}

// wantedOptions is what spec's container has to look like now.
func (n *NativeJobs) wantedOptions(spec JobSpec, sdk, tls bool) (NativePlan, client.ContainerCreateOptions, error) {
	p, err := PlanNative(spec, n.docker.Owner)
	if err != nil {
		return p, client.ContainerCreateOptions{}, err
	}
	options, err := p.createOptionsWithTLS(spec, sdk, tls)
	if err != nil || n.networks == nil {
		return p, options, err
	}
	network, ok, err := n.networks.Current(spec)
	if err != nil || !ok {
		return p, options, err
	}
	return p, joined(options, network), nil
}

// ReleaseIdle releases the networks whose job can no longer have a
// container: held maps a job to its container's name. It holds the jobs'
// lock, so no create is between its network and its container.
func (n *NativeJobs) ReleaseIdle(ctx context.Context, held map[[32]byte]string, release func([32]byte) error) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	records, err := n.records()
	if err != nil {
		return err
	}
	live := map[[32]byte]bool{}
	for _, r := range records {
		live[r.Spec.Digest()] = !r.Removed && !r.CreateNotSent && (!r.Cancel || r.NativeID != "" || r.CreateSent)
	}
	var out []error
	for job, container := range held {
		if live[job] {
			continue
		}
		if _, err := n.docker.ContainerInspect(ctx, container); !cerrdefs.IsNotFound(err) {
			if err != nil {
				out = append(out, err)
			}
			continue
		}
		out = append(out, release(job))
	}
	return errors.Join(out...)
}
