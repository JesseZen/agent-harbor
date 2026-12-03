package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

const (
	agyImportMaxJSON = 4 << 20
	agyOAuthTokenURL = "https://oauth2.googleapis.com/token"
	agyOAuthUserURL  = "https://www.googleapis.com/oauth2/v2/userinfo"
)

type agyImportAccount struct {
	Email        string `json:"email"`
	RefreshToken string `json:"refresh_token"`
}

type agyOAuthClient struct {
	ID     string `json:"client_id"`
	Secret string `json:"client_secret"`
}

type agyOAuthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	Expiry       string `json:"expiry"`
}

type agyConsumerCredential struct {
	Token      agyOAuthToken `json:"token"`
	AuthMethod string        `json:"auth_method"`
	IDToken    string        `json:"id_token,omitempty"`
}

func readAGYImportJSON(path, description string, destination any) error {
	// Opening nonblocking lets us reject a named pipe without waiting for a writer.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("could not open %s", description)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", description)
	}
	data, err := io.ReadAll(io.LimitReader(file, agyImportMaxJSON+1))
	if err != nil {
		return fmt.Errorf("could not read %s", description)
	}
	if len(data) > agyImportMaxJSON {
		return fmt.Errorf("%s is larger than 4 MiB", description)
	}
	if err := json.Unmarshal(data, destination); err != nil {
		// A decoding error can include fragments of the credential file.
		return fmt.Errorf("invalid %s JSON", description)
	}
	return nil
}

func readAGYImportAccount(path, email string) (agyImportAccount, error) {
	var accounts []agyImportAccount
	if err := readAGYImportJSON(path, "Antigravity account file", &accounts); err != nil {
		return agyImportAccount{}, err
	}
	return selectAGYImportAccount(accounts, email)
}

func selectAGYImportAccount(accounts []agyImportAccount, email string) (agyImportAccount, error) {
	if len(accounts) == 0 {
		return agyImportAccount{}, errors.New("the Antigravity account file must contain a nonempty array of accounts")
	}
	if len(accounts) > 1 && email == "" {
		return agyImportAccount{}, errors.New("the file contains multiple accounts; select one with --email EMAIL")
	}
	var selected *agyImportAccount
	for i := range accounts {
		if email != "" && !strings.EqualFold(email, strings.TrimSpace(accounts[i].Email)) {
			continue
		}
		if selected != nil {
			return agyImportAccount{}, errors.New("the selected email occurs more than once in the account file")
		}
		selected = &accounts[i]
	}
	if selected == nil {
		return agyImportAccount{}, errors.New("the selected email is missing from the account file")
	}
	selected.Email = strings.TrimSpace(selected.Email)
	address, err := mail.ParseAddress(selected.Email)
	if err != nil || address.Address != selected.Email || strings.ContainsAny(selected.Email, "\r\n\x1b") {
		return agyImportAccount{}, errors.New("the selected account must contain a plain email address")
	}
	selected.RefreshToken = strings.TrimSpace(selected.RefreshToken)
	if selected.RefreshToken == "" {
		return agyImportAccount{}, errors.New("the selected account is missing its refresh_token")
	}
	return *selected, nil
}

func readAGYImportOAuthClient(path string) (agyOAuthClient, error) {
	var config struct {
		agyOAuthClient
		Installed *agyOAuthClient `json:"installed"`
	}
	if err := readAGYImportJSON(path, "OAuth client file", &config); err != nil {
		return agyOAuthClient{}, err
	}
	if config.Installed != nil {
		if config.ID != "" || config.Secret != "" {
			return agyOAuthClient{}, errors.New("the OAuth client file contains two client configurations")
		}
		config.agyOAuthClient = *config.Installed
	}
	config.ID = strings.TrimSpace(config.ID)
	config.Secret = strings.TrimSpace(config.Secret)
	if config.ID == "" {
		return agyOAuthClient{}, errors.New("the OAuth client file must contain client_id for the application's existing OAuth grant")
	}
	return config.agyOAuthClient, nil
}

func newAGYImportHTTPClient() *http.Client {
	return &http.Client{
		// The transport has no proxy callback, and redirects cannot move credentials.
		Transport: &http.Transport{},
		Timeout:   15 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func exchangeAGYImportCredential(ctx context.Context, client *http.Client, oauth agyOAuthClient, account agyImportAccount) (agyConsumerCredential, error) {
	form := url.Values{
		"client_id":     {oauth.ID},
		"grant_type":    {"refresh_token"},
		"refresh_token": {account.RefreshToken},
	}
	if oauth.Secret != "" {
		form.Set("client_secret", oauth.Secret)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, agyOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return agyConsumerCredential{}, errors.New("could not prepare Google OAuth refresh request")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		IDToken      string `json:"id_token"`
	}
	if err := doAGYImportGoogleRequest(client, request, "OAuth refresh", &token); err != nil {
		return agyConsumerCredential{}, err
	}
	if token.AccessToken == "" || !strings.EqualFold(token.TokenType, "Bearer") || token.ExpiresIn <= 0 || token.ExpiresIn > int64(365*24*time.Hour/time.Second) {
		return agyConsumerCredential{}, errors.New("Google returned an incomplete OAuth credential")
	}
	expiry := time.Now().UTC().Add(time.Duration(token.ExpiresIn) * time.Second)

	request, err = http.NewRequestWithContext(ctx, http.MethodGet, agyOAuthUserURL, nil)
	if err != nil {
		return agyConsumerCredential{}, errors.New("could not prepare Google account identity request")
	}
	request.Header.Set("Authorization", "Bearer "+token.AccessToken)
	var identity struct {
		Email    string `json:"email"`
		Verified bool   `json:"verified_email"`
	}
	if err := doAGYImportGoogleRequest(client, request, "account identity check", &identity); err != nil {
		return agyConsumerCredential{}, err
	}
	if !identity.Verified || !strings.EqualFold(identity.Email, account.Email) {
		return agyConsumerCredential{}, errors.New("Google did not verify the selected email; Antigravity login was not changed")
	}
	if token.RefreshToken == "" {
		token.RefreshToken = account.RefreshToken
	}
	return agyConsumerCredential{
		Token: agyOAuthToken{
			AccessToken:  token.AccessToken,
			RefreshToken: token.RefreshToken,
			TokenType:    "Bearer",
			Expiry:       expiry.Format(time.RFC3339Nano),
		},
		AuthMethod: "consumer",
		IDToken:    token.IDToken,
	}, nil
}

func doAGYImportGoogleRequest(client *http.Client, request *http.Request, operation string, result any) error {
	response, err := client.Do(request)
	if err != nil {
		if request.Context().Err() != nil {
			return request.Context().Err()
		}
		return fmt.Errorf("could not reach Google for %s", operation)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		// Upstream errors can echo credential values.
		return fmt.Errorf("Google rejected the %s (HTTP %d)", operation, response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, agyImportMaxJSON)).Decode(result); err != nil {
		return fmt.Errorf("Google returned an unreadable response for %s", operation)
	}
	return nil
}
