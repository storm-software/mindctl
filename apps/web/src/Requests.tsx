/* -------------------------------------------------------------------

                      🗲 Storm Software - Mindctl

 This code was released as part of the Mindctl project. Mindctl
 is maintained by Storm Software under the Apache-2.0 license, and is
 free for commercial and private use. For more information, please visit
 our licensing page at https://stormsoftware.com/licenses/projects/mindctl.

 Website:                  https://stormsoftware.com
 Repository:               https://github.com/storm-software/mindctl
 Documentation:            https://docs.stormsoftware.com/projects/mindctl
 Contact:                  https://stormsoftware.com/contact

 SPDX-License-Identifier:  Apache-2.0

 ------------------------------------------------------------------- */

// What an approval shows beside the component's own Approve and Reject.
import { XStack, YStack } from "@tamagui/stacks";
import { useState } from "react";
import type { AgentApprovalRequest } from "./components/ui/agent-approval";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import { CodeBlock } from "./components/ui/code-block";
import { Field } from "./components/ui/field";
import { Form } from "./components/ui/form";
import { Input } from "./components/ui/input";
import { ScrollView } from "./components/ui/scroll-view";
import type { AgentRequest, ControlClient } from "./control";
import { attempt, TextForm } from "./ui";

/** Whether a question asks for a secret, which must not show as it is typed. */
export const isSecret = (request: AgentRequest) =>
  request.kind === "question" &&
  Boolean(request.questions?.some(question => question.secret));

export function toApproval(
  client: ControlClient,
  threadId: string,
  agent: string,
  request: AgentRequest
): AgentApprovalRequest {
  return {
    id: request.id,
    title: request.title,
    status: "pending",
    requestedAt: request.createdAt,
    agent,
    description: request.reason,
    details: isSecret(request)
      ? [
          {
            label: "your answer",
            value: (
              <SecretAnswers
                client={client}
                threadId={threadId}
                request={request}
              />
            )
          }
        ]
      : [
          ...(request.detail
            ? [
                {
                  label: "details",
                  value: (
                    <ScrollView width="100%" maxHeight={240}>
                      <CodeBlock margin={0}>
                        <CodeBlock.Pre color="emphasis">
                          <code>{request.detail}</code>
                        </CodeBlock.Pre>
                      </CodeBlock>
                    </ScrollView>
                  )
                }
              ]
            : []),
          {
            label: "or",
            value: (
              <OtherAnswers
                client={client}
                threadId={threadId}
                request={request}
              />
            )
          }
        ]
  };
}

interface AnswerProps {
  client: ControlClient;
  threadId: string;
  request: AgentRequest;
}

function OtherAnswers({ client, threadId, request }: AnswerProps) {
  const [declining, setDeclining] = useState(false);

  return (
    <YStack gap="$2xl">
      <XStack gap="$2xl" flexWrap="wrap">
        {request.session && (
          <Button
            variant="outlined"
            size="sm"
            flexGrow={0}
            onPress={() =>
              void attempt(async () => client.answer(threadId, request.id, "session"))
            }>
            <Button.Text>Allow for session</Button.Text>
          </Button>
        )}
        <Button
          variant="outlined"
          size="sm"
          flexGrow={0}
          aria-expanded={declining}
          onPress={() => setDeclining(!declining)}>
          <Button.Text>Reject with a reason</Button.Text>
        </Button>
      </XStack>
      {declining && (
        <TextForm
          label="Tell the agent what to do instead"
          action="Send"
          onSubmit={async message =>
            client.answer(threadId, request.id, "decline", { message })
          }
        />
      )}
    </YStack>
  );
}

/** Password fields for a request that asks for secrets. */
function SecretAnswers({ client, threadId, request }: AnswerProps) {
  const questions = request.questions ?? [];

  return (
    <Form
      name={`secret-${request.id}`}
      initialValues={Object.fromEntries(
        questions.map((_, index) => [`q${index}`, ""])
      )}
      onSubmit={async ({ get, atoms }) => {
        const typed = get(atoms.values) as Record<string, string>;

        return attempt(async () =>
          client.answer(threadId, request.id, "accept", {
            answers: Object.fromEntries(
              questions.map((question, index) => [
                question.id,
                [typed[`q${index}`] ?? ""]
              ])
            )
          })
        );
      }}>
      <YStack gap="$2xl">
        {questions.map((question, index) => (
          <Field key={question.id} name={`q${index}`} required>
            <Field.Label variant="above">{question.text}</Field.Label>
            {question.options && question.options.length > 0 && (
              <BodyText size="sm" color="$subtle">
                {question.options.map(({ label }) => label).join(", ")}
              </BodyText>
            )}
            <Input>
              <Input.TextBox>
                <Input.TextBox.Value
                  {...(question.secret
                    ? ({ type: "password", autoComplete: "off" } as object)
                    : {})}
                />
              </Input.TextBox>
            </Input>
          </Field>
        ))}
        <Button
          type="submit"
          variant="outlined"
          size="sm"
          flexGrow={0}
          alignSelf="flex-start">
          <Button.Text>Send answer</Button.Text>
        </Button>
      </YStack>
    </Form>
  );
}
