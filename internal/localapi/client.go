// Package localapi adapts the generated OpenAPI client for local integrations.
// Submission credentials stay in the orchestration process, never evaluator I/O.
package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/ctlcmd"
	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
)

const maxResponse = 2 << 20

type Client struct {
	Server string
	api    *contract.ClientWithResponses
	base   *ctlcmd.PluginClient
}

func New(ctx context.Context, server string) (*Client, error) {
	server, err := localdaemon.ValidateURL(server)
	if err != nil {
		return nil, err
	}
	base, err := ctlcmd.NewPluginClient(ctx, server, maxResponse)
	if err != nil {
		return nil, err
	}
	return &Client{Server: server, api: base.API(), base: base}, nil
}

// SceneSpec contains only the inputs to local Policy synchronization.
// A command registration has no pack manifest or evaluator mapping.
type SceneSpec struct {
	Key, Name, YAML, Digest string
}

func packScene(p *pack.Pack) SceneSpec {
	return SceneSpec{p.SceneKey(), p.Manifest.Scene.Name, p.SpecYAML, p.SpecDigest}
}

func (c *Client) EnsureScene(ctx context.Context, p *pack.Pack) (contract.PolicyRevision, error) {
	return c.ensureScene(ctx, packScene(p), false, "")
}

func (c *Client) SyncProjectScene(ctx context.Context, p *pack.Pack) (contract.PolicyRevision, error) {
	return c.syncScene(ctx, packScene(p), true, "")
}

var ErrSceneSpecConflict = errors.New("existing Scene has a different active Spec; refusing to overwrite it")

// SyncCommandScene never replaces an unrelated or concurrently edited policy.
func (c *Client) SyncCommandScene(ctx context.Context, source SceneSpec, previousID string) (contract.PolicyRevision, error) {
	return c.syncScene(ctx, source, previousID != "", previousID)
}

func (c *Client) syncScene(ctx context.Context, source SceneSpec, update bool, previousID string) (contract.PolicyRevision, error) {
	home, err := localdaemon.Home()
	if err != nil {
		return contract.PolicyRevision{}, err
	}
	var revision contract.PolicyRevision
	err = localdaemon.WithLock(filepath.Join(home, "local", "policy-sync", localdaemon.Digest([]byte(c.Server+"\x00"+source.Key))+".lock"), func() error {
		var err error
		revision, err = c.ensureScene(ctx, source, update, previousID)
		if err == nil && (revision.Digest == nil || *revision.Digest != source.Digest) {
			return errors.New("active Spec does not match the project source after synchronization")
		}
		return err
	})
	return revision, err
}

func (c *Client) ensureScene(ctx context.Context, source SceneSpec, synchronize bool, previousID string) (contract.PolicyRevision, error) {
	sceneKey := source.Key
	scene, err := c.api.GetSceneModelWithResponse(ctx, sceneKey)
	if err != nil {
		return contract.PolicyRevision{}, errors.New("cannot read Scene")
	}
	if scene.StatusCode() != 404 {
		revision, err := c.activeRevision(ctx, sceneKey, scene)
		if err != nil {
			return revision, err
		}
		if revision.Digest == nil || *revision.Digest != source.Digest {
			if synchronize && (previousID == "" || previousID == revision.Id) {
				return c.publishProjectSpec(ctx, source, revision)
			}
			return revision, ErrSceneSpecConflict
		}
		return revision, nil
	}
	created, err := c.api.InitializeSceneWithResponse(ctx, sceneKey,
		&contract.InitializeSceneParams{XGuardrailCSRF: "1", IdempotencyKey: "pack-init-" + localdaemon.Digest([]byte(sceneKey))},
		contract.InitializeSceneJSONRequestBody{Name: source.Name, DefaultPolicyName: "default", Yaml: source.YAML})
	if err != nil {
		return contract.PolicyRevision{}, errors.New("Scene initialization outcome is unknown; inspect server state before retrying")
	}
	if err := c.base.Check(created, "initialize Scene", true, 200, 201); err != nil {
		return contract.PolicyRevision{}, err
	}
	// Read back the active revision instead of assuming an initialization response
	// has the same envelope on an idempotent replay.
	return c.CurrentRevision(ctx, sceneKey)
}

func (c *Client) CurrentRevision(ctx context.Context, sceneKey string) (contract.PolicyRevision, error) {
	var empty contract.PolicyRevision
	scene, err := c.api.GetSceneModelWithResponse(ctx, sceneKey)
	if err != nil {
		return empty, errors.New("cannot read pack Scene")
	}
	return c.activeRevision(ctx, sceneKey, scene)
}

func (c *Client) activeRevision(ctx context.Context, sceneKey string, scene *contract.GetSceneModelResponse) (contract.PolicyRevision, error) {
	var empty contract.PolicyRevision
	if err := c.base.Check(scene, "read Scene", false, 200); err != nil {
		return empty, err
	}
	if scene.JSON200 == nil || scene.JSON200.Key != sceneKey || scene.JSON200.DefaultPolicyId == nil {
		return empty, errors.New("pack Scene has no default Policy")
	}
	policy, err := c.api.GetPolicyWithResponse(ctx, *scene.JSON200.DefaultPolicyId)
	if err != nil {
		return empty, errors.New("cannot read pack Policy")
	}
	if err := c.base.Check(policy, "read pack Policy", false, 200); err != nil {
		return empty, err
	}
	if policy.JSON200 == nil || policy.JSON200.ActiveRevisionId == nil {
		return empty, errors.New("pack Policy has no active Revision")
	}
	revision, err := c.api.GetPolicyRevisionWithResponse(ctx, *policy.JSON200.ActiveRevisionId)
	if err != nil {
		return empty, errors.New("cannot read active pack Revision")
	}
	if err := c.base.Check(revision, "read pack Revision", false, 200); err != nil {
		return empty, err
	}
	if revision.JSON200 == nil || revision.JSON200.Id != *policy.JSON200.ActiveRevisionId ||
		revision.JSON200.PolicyId != policy.JSON200.Id || revision.JSON200.Status != "PUBLISHED" || revision.JSON200.Digest == nil {
		return empty, errors.New("invalid active pack Revision")
	}
	return *revision.JSON200, nil
}

func (c *Client) CreateRun(ctx context.Context, scene string, change any, references []contract.RunReference) (contract.PolicyRun, string, error) {
	var empty contract.PolicyRun
	data, err := json.Marshal(change)
	if err != nil {
		return empty, "", err
	}
	id, err := localdaemon.ID()
	if err != nil {
		return empty, "", err
	}
	body := contract.CreatePolicyRunJSONRequestBody{SceneKey: scene, ChangeSet: data}
	if len(references) > 0 {
		body.References = &references
	}
	created, err := c.api.CreatePolicyRunWithResponse(ctx, &contract.CreatePolicyRunParams{IdempotencyKey: id}, body)
	if err != nil {
		return empty, "", fmt.Errorf("Run creation outcome is unknown (operation %s); inspect server state before retrying", id)
	}
	if err := c.base.Check(created, "create evaluation Run", true, 201); err != nil {
		return empty, "", err
	}
	if created.JSON201 == nil || created.JSON201.Run.SceneKey != scene || created.JSON201.Run.Status != "OPEN" ||
		created.JSON201.SubmissionCredential.RunId != created.JSON201.Run.Id || created.JSON201.SubmissionCredential.Token == "" {
		return empty, "", errors.New("invalid Run creation response")
	}
	return created.JSON201.Run, created.JSON201.SubmissionCredential.Token, nil
}

func (c *Client) Run(ctx context.Context, id string) (contract.PolicyRun, error) {
	value, err := c.api.GetPolicyRunWithResponse(ctx, id)
	if err != nil {
		return contract.PolicyRun{}, errors.New("cannot read authoritative Run")
	}
	if err := c.base.Check(value, "read authoritative Run", false, 200); err != nil {
		return contract.PolicyRun{}, err
	}
	if value.JSON200 == nil || value.JSON200.Id != id {
		return contract.PolicyRun{}, errors.New("Run identity does not match")
	}
	return *value.JSON200, nil
}

func (c *Client) Submit(ctx context.Context, runID, token string, snapshot domainrun.SubmissionSnapshot) error {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	var body contract.SubmitSnapshotJSONRequestBody
	if err := json.Unmarshal(data, &body); err != nil {
		return err
	}
	operation, err := localdaemon.ID()
	if err != nil {
		return err
	}
	result, err := c.api.SubmitSnapshotWithResponse(ctx, runID,
		&contract.SubmitSnapshotParams{IdempotencyKey: operation}, body,
		func(_ context.Context, request *http.Request) error {
			request.Header.Set("Authorization", "Bearer "+token)
			return nil
		})
	if err != nil {
		return fmt.Errorf("Submission outcome is unknown for Run %s; read its authoritative state before retrying", runID)
	}
	return c.base.Check(result, "submit evaluation snapshot", true, 200, 201)
}

func (c *Client) publishProjectSpec(ctx context.Context, source SceneSpec, previous contract.PolicyRevision) (contract.PolicyRevision, error) {
	var empty contract.PolicyRevision
	// Publish the supplied YAML directly, leaving any human draft untouched.
	operation, err := localdaemon.ID()
	if err != nil {
		return empty, err
	}
	published, err := c.api.PublishPolicyRevisionWithResponse(ctx, previous.PolicyId, &contract.PublishPolicyRevisionParams{XGuardrailCSRF: "1", IdempotencyKey: operation}, contract.PublishPolicyRevisionRequest{Yaml: source.YAML})
	if err != nil {
		return empty, errors.New("project Spec publication outcome is unknown; inspect the Policy before retrying")
	}
	if err := c.base.Check(published, "publish project Spec", true, 201); err != nil {
		return empty, err
	}
	if published.JSON201 == nil || published.JSON201.PolicyId != previous.PolicyId || published.JSON201.Digest == nil || *published.JSON201.Digest != source.Digest {
		return empty, errors.New("published project Spec identity mismatch")
	}
	activated, err := c.api.ActivatePolicyRevisionWithResponse(ctx, previous.PolicyId, &contract.ActivatePolicyRevisionParams{XGuardrailCSRF: "1"}, contract.ActivatePolicyRevisionRequest{PolicyRevisionId: published.JSON201.Id, ExpectedActiveRevisionId: &previous.Id})
	if err != nil {
		return empty, errors.New("project Spec activation outcome is unknown; inspect the active Revision before retrying")
	}
	if err := c.base.Check(activated, "activate project Spec", true, 200); err != nil {
		return empty, err
	}
	current, err := c.CurrentRevision(ctx, source.Key)
	if err != nil {
		return empty, err
	}
	if current.Id != published.JSON201.Id || current.Digest == nil || *current.Digest != source.Digest {
		return empty, errors.New("active project Spec changed during synchronization; evaluate again")
	}
	return current, nil
}
