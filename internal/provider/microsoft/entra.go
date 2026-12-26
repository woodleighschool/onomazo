package microsoft

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/microsoftgraph/msgraph-sdk-go/models/odataerrors"
	graphusers "github.com/microsoftgraph/msgraph-sdk-go/users"
	"golang.org/x/sync/errgroup"

	"github.com/woodleighschool/onomazo/internal/domain"
)

const checkMemberGroupsLimit = 20

// ResolveUsers fetches only the distinct inventory-associated users and configured group aliases.
func (c *Client) ResolveUsers(
	ctx context.Context,
	identifiers []string,
	groupAliases map[string][]string,
	concurrency int,
) (map[string]domain.User, error) {
	if c == nil || c.graph == nil {
		return nil, fmt.Errorf("graph client is required")
	}
	if concurrency <= 0 {
		return nil, fmt.Errorf("concurrency must be greater than zero")
	}
	identifiers = uniqueSorted(identifiers)
	if len(identifiers) == 0 {
		return map[string]domain.User{}, nil
	}
	groupIDs, aliasesByID := prepareGroupAliases(groupAliases)

	results := make([]domain.User, len(identifiers))
	group, workerCtx := errgroup.WithContext(ctx)
	group.SetLimit(concurrency)
	for index, identifier := range identifiers {
		if workerCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			user, err := c.resolveUser(workerCtx, identifier, groupIDs, aliasesByID)
			if err != nil {
				return fmt.Errorf("resolve Entra user: %w", err)
			}
			results[index] = user
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	users := make(map[string]domain.User, len(identifiers))
	for index, identifier := range identifiers {
		users[identifier] = results[index]
	}
	return users, nil
}

func (c *Client) resolveUser(
	ctx context.Context,
	identifier string,
	groupIDs []string,
	aliasesByID map[string][]string,
) (domain.User, error) {
	response, err := c.graph.Users().ByUserId(identifier).Get(
		ctx,
		&graphusers.UserItemRequestBuilderGetRequestConfiguration{
			QueryParameters: &graphusers.UserItemRequestBuilderGetQueryParameters{
				Select: []string{
					"id",
					"userPrincipalName",
					"mailNickname",
					"displayName",
					"department",
				},
			},
		},
	)
	if err != nil {
		if failure, ok := errors.AsType[*odataerrors.ODataError](err); ok && failure.GetStatusCode() == http.StatusNotFound && failure.GetErrorEscaped() != nil {
			switch dereference(failure.GetErrorEscaped().GetCode()) {
			case "Request_ResourceNotFound", "ResourceNotFound":
				return domain.User{}, nil
			}
		}
		return domain.User{}, requestError{err}
	}
	if response == nil || dereference(response.GetId()) == "" {
		return domain.User{}, fmt.Errorf("graph returned no user ID")
	}
	groups, err := c.checkGroupAliases(ctx, dereference(response.GetId()), groupIDs, aliasesByID)
	if err != nil {
		return domain.User{}, err
	}
	return domain.User{
		Present:           true,
		ID:                dereference(response.GetId()),
		MailNickname:      dereference(response.GetMailNickname()),
		UserPrincipalName: dereference(response.GetUserPrincipalName()),
		DisplayName:       dereference(response.GetDisplayName()),
		Department:        dereference(response.GetDepartment()),
		Groups:            groups,
	}, nil
}

func (c *Client) checkGroupAliases(
	ctx context.Context,
	userID string,
	groupIDs []string,
	aliasesByID map[string][]string,
) ([]string, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	aliases := make(map[string]struct{})
	for batch := range slices.Chunk(groupIDs, checkMemberGroupsLimit) {
		body := graphusers.NewItemCheckMemberGroupsPostRequestBody()
		body.SetGroupIds(batch)
		response, err := c.graph.Users().ByUserId(userID).CheckMemberGroups().PostAsCheckMemberGroupsPostResponse(
			ctx,
			body,
			nil,
		)
		if err != nil {
			return nil, fmt.Errorf("check Entra groups: %w", requestError{err})
		}
		if response == nil || response.GetValue() == nil {
			return nil, fmt.Errorf("check Entra groups: Graph returned no collection")
		}
		for _, groupID := range response.GetValue() {
			groupID = strings.ToLower(groupID)
			if !slices.Contains(batch, groupID) {
				return nil, fmt.Errorf("check Entra groups: Graph returned an unrequested group")
			}
			for _, alias := range aliasesByID[groupID] {
				aliases[alias] = struct{}{}
			}
		}
	}
	result := make([]string, 0, len(aliases))
	for alias := range aliases {
		result = append(result, alias)
	}
	slices.Sort(result)
	return result, nil
}

func prepareGroupAliases(groupAliases map[string][]string) ([]string, map[string][]string) {
	aliasesByID := make(map[string][]string)
	for alias, groupIDs := range groupAliases {
		for _, groupID := range groupIDs {
			id := strings.ToLower(groupID)
			aliasesByID[id] = append(aliasesByID[id], alias)
		}
	}
	groupIDs := make([]string, 0, len(aliasesByID))
	for groupID, aliases := range aliasesByID {
		slices.Sort(aliases)
		aliasesByID[groupID] = slices.Compact(aliases)
		groupIDs = append(groupIDs, groupID)
	}
	slices.Sort(groupIDs)
	return groupIDs, aliasesByID
}

func uniqueSorted(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			result = append(result, value)
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func dereference(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
