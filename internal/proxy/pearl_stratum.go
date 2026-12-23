package proxy

import (
	"encoding/json"
	"strings"
)

// PRL / PearlHash on F2Pool uses object-shaped Stratum params:
// mining.authorize: {"wallet":"account","worker":"rig","pass":"x","agent":"..."}
// mining.notify:    {"job_id":"...","header":"...","target":"...","height":...}
// mining.submit:    {"job_id":"...","plain_proof":"..."} (some miners also echo worker).
// The pre-existing array-style helpers remain the default for all other coins.
func isPearlStratumCurrency(currency string) bool {
	return strings.EqualFold(strings.TrimSpace(currency), "PRL")
}

func stratumStringField(obj map[string]any, key string) string {
	if obj == nil {
		return ""
	}
	value, _ := obj[key].(string)
	return strings.TrimSpace(value)
}

// canonicalStratumLoginFromObject folds authorized identity fields into the
// platform's usual "wallet.worker" identity. The agent field is software
// metadata, never a miner identity, and must not become a worker name.
func canonicalStratumLoginFromObject(obj map[string]any) string {
	for _, key := range []string{"login", "user"} {
		if value := stratumStringField(obj, key); value != "" {
			return value
		}
	}
	if wallet := stratumStringField(obj, "wallet"); wallet != "" {
		if worker := stratumStringField(obj, "worker"); worker != "" && !strings.Contains(wallet, ".") {
			return wallet + "." + worker
		}
		return wallet
	}
	return stratumStringField(obj, "worker")
}

// canonicalStratumLoginFromParams accepts both classic array params and the
// object-shaped PRL params used by F2Pool and compatible Pearl pools.
func canonicalStratumLoginFromParams(raw json.RawMessage) string {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return ""
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	switch params := value.(type) {
	case []any:
		if len(params) == 0 {
			return ""
		}
		if login, ok := params[0].(string); ok {
			return strings.TrimSpace(login)
		}
		if obj, ok := params[0].(map[string]any); ok {
			return canonicalStratumLoginFromObject(obj)
		}
	case map[string]any:
		return canonicalStratumLoginFromObject(params)
	}
	return ""
}

func splitPearlObjectLogin(login string) (wallet, worker string) {
	login = strings.TrimSpace(login)
	if dot := strings.IndexByte(login, '.'); dot > 0 {
		return login[:dot], login[dot+1:]
	}
	return login, ""
}

// pearlAuthorizeLine builds an object-shaped mining.authorize request. When the
// original miner authorize params are available they are reused as a template so
// dialect fields (for example encoding/type/agent) stay consistent with the miner;
// only identity fields are replaced.
func pearlAuthorizeLine(id, login string, template json.RawMessage) ([]byte, error) {
	params := make(map[string]any)
	if len(template) > 0 {
		var original map[string]any
		if json.Unmarshal(template, &original) == nil {
			for key, value := range original {
				params[key] = value
			}
		}
	}
	wallet, worker := splitPearlObjectLogin(login)
	delete(params, "login")
	delete(params, "user")
	params["wallet"] = wallet
	if worker != "" {
		params["worker"] = worker
	} else {
		delete(params, "worker")
	}
	if _, ok := params["pass"]; !ok {
		params["pass"] = "x"
	}
	if _, ok := params["agent"]; !ok {
		params["agent"] = "AeroTunnel/1.0"
	}
	return json.Marshal(map[string]any{
		"id":     id,
		"method": "mining.authorize",
		"params": params,
	})
}

// rewriteObjectStratumIdentity rewrites an object-params authorize/login/submit.
// For Pearl objects with a wallet field, wallet and worker are separate fields
// and both must be updated; classic object keys keep their prior behavior.
func rewriteObjectStratumIdentity(obj map[string]any, target FeeTarget, fixedLogin string) bool {
	original := canonicalStratumLoginFromObject(obj)
	if original == "" {
		return false
	}
	next := fixedLogin
	if next == "" {
		next = formatFeeLogin(target, original)
	}
	if _, hasWallet := obj["wallet"]; hasWallet {
		wallet, worker := splitPearlObjectLogin(next)
		obj["wallet"] = wallet
		if worker != "" {
			obj["worker"] = worker
		} else {
			delete(obj, "worker")
		}
		return true
	}
	for _, key := range []string{"login", "user", "worker"} {
		if _, ok := obj[key].(string); ok {
			obj[key] = next
			return true
		}
	}
	return false
}
