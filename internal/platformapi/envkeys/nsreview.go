// SPDX-License-Identifier: Apache-2.0

package envkeys

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	authnv1 "k8s.io/api/authentication/v1"
)

// BoundObject is what the namespace review reads of the pod or the
// ServiceAccount a token is bound to.
type BoundObject struct {
	UID     string
	Deleted time.Time // deletionTimestamp; zero while the object is not being deleted
}

// BoundObjectFunc reads one object of ACH's namespace by name; ok is false
// when it does not exist.
type BoundObjectFunc func(ctx context.Context, name string) (obj BoundObject, ok bool, err error)

// boundObjectLeeway is the API server's own: a token outlives the deletion
// of the object it is bound to by this long, and may start this early.
const boundObjectLeeway = time.Minute

// NamespaceTokenReview answers like TokenReview for the ServiceAccounts of
// one namespace, with no cluster-scoped call (Helm scope=namespace). The
// verified claims name the namespace, the ServiceAccount and the pod; the
// ServiceAccount and the pod must still exist with the UIDs the token was
// bound to, which is the API server's check. A token of another namespace is
// not authenticated.
func NamespaceTokenReview(
	namespace string, claims func(context.Context, string) ([]byte, error), pod, serviceAccount BoundObjectFunc,
) TokenReviewFunc {
	refused := func(why string) (authnv1.TokenReviewStatus, error) {
		return authnv1.TokenReviewStatus{Error: why}, nil
	}
	type ref struct {
		Name string `json:"name"`
		UID  string `json:"uid"`
	}
	return func(ctx context.Context, token, audience string) (authnv1.TokenReviewStatus, error) {
		payload, err := claims(ctx, token)
		if errors.Is(err, ErrSATokenInvalid) {
			return refused("invalid token")
		}
		if err != nil {
			return authnv1.TokenReviewStatus{}, err
		}
		var c struct {
			Aud jwt.Audience     `json:"aud"`
			Nbf *jwt.NumericDate `json:"nbf"`
			K8s struct {
				Namespace      string `json:"namespace"`
				Pod            *ref   `json:"pod"`
				ServiceAccount ref    `json:"serviceaccount"`
			} `json:"kubernetes.io"`
		}
		now := time.Now()
		switch {
		case json.Unmarshal(payload, &c) != nil || c.K8s.ServiceAccount.Name == "":
			return refused("not a ServiceAccount token")
		case c.Nbf != nil && c.Nbf.Time().After(now.Add(boundObjectLeeway)):
			return refused("token is not valid yet")
		case !slices.Contains(c.Aud, audience):
			return refused("token is for another audience")
		case c.K8s.Namespace != namespace:
			return refused("ServiceAccount of another namespace")
		}
		live := func(get BoundObjectFunc, r ref) (bool, error) {
			o, ok, err := get(ctx, r.Name)
			return ok && r.UID != "" && o.UID == r.UID &&
				(o.Deleted.IsZero() || !o.Deleted.Before(now.Add(-boundObjectLeeway))), err
		}
		if ok, err := live(serviceAccount, c.K8s.ServiceAccount); err != nil {
			return authnv1.TokenReviewStatus{}, err
		} else if !ok {
			return refused("ServiceAccount no longer exists")
		}
		st := authnv1.TokenReviewStatus{
			Authenticated: true,
			Audiences:     []string{audience},
			User: authnv1.UserInfo{
				Username: saUserPrefix + namespace + ":" + c.K8s.ServiceAccount.Name,
				UID:      c.K8s.ServiceAccount.UID,
			},
		}
		if c.K8s.Pod == nil {
			return st, nil // not pod-bound: the handler refuses it by the missing extras
		}
		if ok, err := live(pod, *c.K8s.Pod); err != nil {
			return authnv1.TokenReviewStatus{}, err
		} else if !ok {
			return refused("pod no longer exists")
		}
		st.User.Extra = map[string]authnv1.ExtraValue{
			extraPodName: {c.K8s.Pod.Name},
			extraPodUID:  {c.K8s.Pod.UID},
		}
		return st, nil
	}
}
