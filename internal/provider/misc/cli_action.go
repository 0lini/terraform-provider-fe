// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package misc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ action.Action                   = (*cliAction)(nil)
	_ action.ActionWithConfigure      = (*cliAction)(nil)
	_ action.ActionWithValidateConfig = (*cliAction)(nil)
)

type cliAction struct{ client *client.Client }

func NewCLIAction() action.Action {
	return &cliAction{}
}

func (a *cliAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cli"
}

func (a *cliAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Executes CLI commands in order through the Fabric Engine CLI API. Some commands may execute correctly and show the correct output but they may show `failed`, one command that triggers this is `show sys-info`. Commands can affect configuration managed by other resources. Use Terraform's sensitive() function, for example commands = sensitive(local.commands), to mark configuration values as sensitive so Terraform hides them in normal CLI configuration displays when invoking the action. This does not redact provider progress messages; leave show_in_out false to mask command inputs and outputs there. Requires Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"commands": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "CLI commands separated by newlines, for example using a Terraform heredoc. Blank lines are ignored. Commands are sent as a JSON array in their original order.",
			},
			"continue_on_failure": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Ask the device to continue executing the batch after a command fails. Defaults to false. Command failures still cause the action to report an error after the batch completes.",
			},
			"show_in_out": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Display unmasked cliInput and cliOutput values in action progress output. Defaults to false, including when omitted, replacing both fields with **** while preserving the response structure, status codes, and metadata. debugLog fields are always removed. Setting this to true may expose commands, credentials, and other sensitive information in terminal output and CI logs, even when commands is marked sensitive().",
			},
		},
	}
}

func (a *cliAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (a *cliAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var commands types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("commands"), &commands)...)
	if resp.Diagnostics.HasError() || commands.IsUnknown() {
		return
	}
	if commands.IsNull() || strings.TrimSpace(commands.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("commands"), "Missing CLI commands", "The commands attribute must contain at least one nonblank CLI command.")
	}
}

func (a *cliAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config struct {
		Commands          types.String `tfsdk:"commands"`
		ContinueOnFailure types.Bool   `tfsdk:"continue_on_failure"`
		ShowInOut         types.Bool   `tfsdk:"show_in_out"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Commands.IsNull() || config.Commands.IsUnknown() || strings.TrimSpace(config.Commands.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("commands"), "Missing CLI commands", "The commands attribute must contain at least one known, nonblank CLI command before invoking the action.")
		return
	}
	if config.ContinueOnFailure.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("continue_on_failure"), "Unknown continuation setting", "The continue_on_failure attribute must be known before invoking the action.")
		return
	}
	if !configure.Ready(a.client, &resp.Diagnostics) {
		return
	}
	var commands []string
	var commandLines []int
	for lineIndex, command := range strings.Split(strings.ReplaceAll(config.Commands.ValueString(), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(command) != "" {
			commands = append(commands, command)
			commandLines = append(commandLines, lineIndex+1)
		}
	}
	endpoint := fmt.Sprintf("/v0/operation/system/cli?continue_on_failure=%t", config.ContinueOnFailure.ValueBool())
	var rawResponse json.RawMessage
	if err := a.client.Do(ctx, http.MethodPost, endpoint, commands, &rawResponse); err != nil {
		resp.Diagnostics.AddError("Error executing CLI commands", err.Error())
		return
	}
	if len(rawResponse) == 0 {
		if resp.SendProgress != nil {
			resp.SendProgress(action.InvokeProgressEvent{Message: "CLI request completed successfully with no response body."})
		}
		return
	}
	var result struct {
		Data []struct {
			StatusCode int `json:"statusCode"`
		} `json:"data"`
		Metadata struct {
			Failed  int `json:"failed"`
			Skipped int `json:"skipped"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(rawResponse, &result); err != nil {
		resp.Diagnostics.AddError("Error decoding CLI response", err.Error())
		return
	}
	if resp.SendProgress != nil {
		// debugLog is never shown, as for errors, even with show_in_out:
		// it holds the decoded login token, not command input or output.
		output := client.WithoutDebugLog(rawResponse)
		if !config.ShowInOut.ValueBool() {
			var response map[string]json.RawMessage
			if err := json.Unmarshal(output, &response); err != nil {
				resp.Diagnostics.AddError("Error masking CLI response", "The CLI response could not be decoded for masking.")
				return
			}
			var data []map[string]json.RawMessage
			if err := json.Unmarshal(response["data"], &data); err != nil && response["data"] != nil {
				resp.Diagnostics.AddError("Error masking CLI response", "The CLI command results could not be decoded for masking.")
				return
			}
			for _, command := range data {
				for _, field := range []string{"cliInput", "cliOutput"} {
					if _, present := command[field]; present {
						command[field] = json.RawMessage(`"****"`)
					}
				}
			}
			if response["data"] != nil {
				maskedData, err := json.Marshal(data)
				if err != nil {
					resp.Diagnostics.AddError("Error masking CLI response", "The masked CLI command results could not be encoded.")
					return
				}
				response["data"] = maskedData
			}
			masked, err := json.MarshalIndent(response, "", "  ")
			if err != nil {
				resp.Diagnostics.AddError("Error masking CLI response", "The masked CLI response could not be encoded.")
				return
			}
			output = masked
		}
		resp.SendProgress(action.InvokeProgressEvent{Message: "CLI response:\n" + string(output)})
	}
	for index, command := range result.Data {
		if command.StatusCode < 200 || command.StatusCode >= 300 {
			location := fmt.Sprintf("CLI command %d", index+1)
			if index < len(commandLines) {
				location += fmt.Sprintf(" (line %d of commands)", commandLines[index])
			}
			resp.Diagnostics.AddError("CLI command failed",
				fmt.Sprintf("%s returned status %d. Successful commands are not rolled back.", location, command.StatusCode))
		}
	}
	if result.Metadata.Failed > 0 && !resp.Diagnostics.HasError() {
		resp.Diagnostics.AddError("CLI commands failed", fmt.Sprintf("The device reported %d failed CLI commands. Successful commands are not rolled back.", result.Metadata.Failed))
	}
	if result.Metadata.Skipped > 0 {
		resp.Diagnostics.AddError("CLI commands skipped", fmt.Sprintf("The device skipped %d CLI commands. Successful commands are not rolled back.", result.Metadata.Skipped))
	}
}
